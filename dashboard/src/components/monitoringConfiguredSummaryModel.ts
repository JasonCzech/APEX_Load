import type { WebSocketConnectionState } from '../hooks/useWebSocket'
import type {
  APMIntegrationProfilesResponse,
  DashboardAuditEvent,
  FleetAlert,
  FleetCapacityResponse,
  HealthResponse,
  InfrastructureMonitorPacksResponse,
  RunCalendarResponse,
  ScenarioScheduleHealth,
  SystemInventoryResponse,
  SystemReadinessResponse,
  TelemetryDiagnosticEntry,
} from '../types'
import type { ClusterConnection } from '../types/cluster'
import type { FleetPool } from '../types/fleet'
import type { ConfiguredSettingEntry } from './settingsConfiguredSummaryModel'
import type { IncidentHealth } from './thresholdIncidentModel'
import type { MonitoringCategoryKey } from './monitoringHelpCatalog'
import { fleetCapacitySummary } from '../utils/fleetCapacitySummary'

export interface ChildPanelSummaries {
  runMonitorSources?: { status: 'no-project' | 'checking' | 'disabled' | 'enabled' | 'error'; sourceCount: number; collectorCount: number; error?: string }
  collectors?: { total: number; online: number; stale: number; offline: number; pending: number; loading: boolean; error: string; noProject?: boolean }
  elkConnections?: { total: number; enabled: number; loading: boolean; error: string; restricted?: boolean; noProject?: boolean }
  dynatraceConnections?: { total: number; enabled: number; loading: boolean; error: string; noProject?: boolean }
  prometheusConnections?: { total: number; enabled: number; loading: boolean; error: string; noProject?: boolean }
  timeslots?: { total: number; approved: number; pending: number; loading: boolean; error: string; noProject?: boolean }
  platformEvidence?: { loaded: boolean; seriesCount: number; error: string; access: 'allowed' | 'denied' | 'loading' }
}

export const SCHEDULE_SWEEP_STALE_MS = 2 * 60 * 1000

export interface ScheduleHealthEvaluation {
  severity: 'healthy' | 'unknown' | 'warning' | 'danger'
  label: string
  summary: string
  configured: number
  enabled: number
  due: number
  blocked: number
  failed: number
  pendingApproval: number
  failedSweepCount: number
  staleSweepCount: number
  missingSweepCount: number
}

export function evaluateScheduleHealth(
  health: ScenarioScheduleHealth | null,
  now = Date.now(),
  forbidden = false,
): ScheduleHealthEvaluation {
  const emptyStats = {
    configured: 0,
    enabled: 0,
    due: 0,
    blocked: 0,
    failed: 0,
    pendingApproval: 0,
    failedSweepCount: 0,
    staleSweepCount: 0,
    missingSweepCount: 0,
  }
  if (!health && forbidden) {
    return {
      severity: 'unknown',
      label: 'not shown',
      summary: 'Scheduler health is shown to workspace-wide viewers and administrators.',
      ...emptyStats,
    }
  }
  if (!health) {
    return {
      severity: 'unknown',
      label: 'checking',
      summary: 'Schedule health is unavailable.',
      ...emptyStats,
    }
  }

  const sweeps = Object.entries(health.sweeps || {})
  const domainSweeps = sweeps.filter(([name]) => name !== 'scheduler')
  const failedDomainSweeps = domainSweeps.filter(([, sweep]) => Boolean(sweep.last_error?.trim()))
  const schedulerFailure = sweeps.filter(([name, sweep]) => name === 'scheduler' && Boolean(sweep.last_error?.trim()))
  const failedSweeps = failedDomainSweeps.length > 0 ? failedDomainSweeps : schedulerFailure
  const freshnessSweeps = domainSweeps.length > 0 ? domainSweeps : sweeps
  const staleSweeps = freshnessSweeps.filter(([, sweep]) => {
    if (!sweep.last_sweep_at) return true
    const lastSweepAt = Date.parse(sweep.last_sweep_at)
    return Number.isNaN(lastSweepAt) || now - lastSweepAt > SCHEDULE_SWEEP_STALE_MS
  })
  const scenarioConfigured = health.total
  const planConfigured = health.execution_plan_total || 0
  const oneTimeConfigured = health.one_time_scheduled || 0
  const configured = scenarioConfigured + planConfigured + oneTimeConfigured
  const enabled = health.enabled + (health.execution_plan_enabled || 0)
  const due = health.due + (health.execution_plan_due || 0) + (health.one_time_due || 0)
  const blocked = health.blocked + (health.execution_plan_blocked || 0)
  const pendingApproval = health.pending_approval + (health.execution_plan_awaiting_approval || 0)
  const sweepNames = new Set(sweeps.map(([name]) => name))
  const missingSweeps = [
    scenarioConfigured > 0 && !sweepNames.has('scenario') ? 'scenario' : '',
    planConfigured > 0 && !sweepNames.has('execution_plan') ? 'execution_plan' : '',
    oneTimeConfigured > 0 && !sweepNames.has('one_time') ? 'one_time' : '',
  ].filter(Boolean)

  const details = [
    scenarioConfigured > 0 ? `${health.enabled}/${scenarioConfigured} scenario schedules enabled` : '',
    planConfigured > 0 ? `${health.execution_plan_enabled || 0}/${planConfigured} execution-plan schedules enabled` : '',
    oneTimeConfigured > 0 ? `${oneTimeConfigured} one-time runs scheduled` : '',
    due > 0 ? `${due} due across all schedule domains` : '',
    health.failed > 0 ? `${health.failed} scenario occurrences failed` : '',
    health.blocked > 0 ? `${health.blocked} scenario occurrences blocked` : '',
    (health.execution_plan_blocked || 0) > 0 ? `${health.execution_plan_blocked} execution-plan schedules blocked` : '',
    (health.execution_plan_awaiting_approval || 0) > 0 ? `${health.execution_plan_awaiting_approval} execution-plan run${health.execution_plan_awaiting_approval === 1 ? ' is' : 's are'} waiting for approval (Scenarios › Execution plans)` : '',
    (health.execution_plan_waiting_previous_run || 0) > 0 ? `${health.execution_plan_waiting_previous_run} execution-plan run${health.execution_plan_waiting_previous_run === 1 ? ' is' : 's are'} queued behind the plan's previous run` : '',
    health.pending_approval > 0 ? `${health.pending_approval} pending approval` : '',
    health.storage_error ? `Storage: ${health.storage_error}` : '',
    failedSweeps.length > 0 ? `Failed sweeps: ${failedSweeps.map(([name]) => name).join(', ')}` : '',
    missingSweeps.length > 0 ? `Missing sweep evidence: ${missingSweeps.join(', ')}` : '',
    staleSweeps.length > 0 ? `Stale sweeps: ${staleSweeps.map(([name]) => name).join(', ')}` : '',
  ].filter(Boolean).join('. ')

  const stats = {
    configured,
    enabled,
    due,
    blocked,
    failed: health.failed,
    pendingApproval,
    failedSweepCount: failedSweeps.length,
    staleSweepCount: staleSweeps.length,
    missingSweepCount: missingSweeps.length,
  }

  if (health.storage_error) return { severity: 'danger', label: 'storage error', summary: details, ...stats }
  if (health.is_leader === false) return { severity: 'danger', label: 'standby response', summary: `Schedule health was served by a non-leader controller. ${details}`.trim(), ...stats }
  if (failedSweeps.length > 0) return { severity: 'danger', label: `${failedSweeps.length} sweep failed`, summary: details, ...stats }
  if (health.failed > 0) return { severity: 'danger', label: `${health.failed} failed`, summary: details, ...stats }
  if (health.blocked > 0) return { severity: 'danger', label: `${health.blocked} blocked`, summary: details, ...stats }
  if ((health.execution_plan_blocked || 0) > 0) return { severity: 'danger', label: `${health.execution_plan_blocked} plan blocked`, summary: details, ...stats }
  if (missingSweeps.length > 0) return { severity: 'warning', label: `${missingSweeps.length} sweep pending`, summary: details, ...stats }
  if (staleSweeps.length > 0) return { severity: 'warning', label: `${staleSweeps.length} sweep stale`, summary: details, ...stats }
  if (health.pending_approval > 0) return { severity: 'warning', label: `${health.pending_approval} approval`, summary: details, ...stats }
  if ((health.execution_plan_awaiting_approval || 0) > 0) return { severity: 'warning', label: `${health.execution_plan_awaiting_approval} plan approval`, summary: details, ...stats }
  if (due > 0) return { severity: 'warning', label: `${due} due`, summary: details, ...stats }
  if (configured > 0) return { severity: 'healthy', label: `${configured} configured`, summary: details, ...stats }
  return { severity: 'unknown', label: 'no schedules', summary: 'No schedules configured.', ...stats }
}

export interface MonitoringConfiguredEntry extends ConfiguredSettingEntry {
  categoryId: MonitoringCategoryKey
  cardId: string
  attention: boolean
}

export interface MonitoringConfiguredGroup {
  id: string
  title: string
  entries: MonitoringConfiguredEntry[]
}

export interface MonitoringConfiguredSummary {
  groups: MonitoringConfiguredGroup[]
  totalCount: number
  attentionCount: number
}

export type MonitoringConfiguredFilterMode = 'all' | 'attention'

export interface MonitoringConfiguredSummaryInput {
  projectId?: string
  projectName?: string
  canManageSystem?: boolean
  canManageProjects?: boolean
  globalObservers?: 'allowed' | 'denied' | 'loading'
  connectionState: WebSocketConnectionState
  health: HealthResponse | null
  inventory: SystemInventoryResponse | null
  readiness: SystemReadinessResponse | null
  readinessFetchState: 'loading' | 'loaded' | 'stale' | 'error'
  servicesCount: number
  runningServicesCount: number
  nativeAnalysisAvailable: boolean
  fleetCapacity: FleetCapacityResponse | null
  fleetAlerts: FleetAlert[] | null
  fleetAuditEvents: DashboardAuditEvent[]
  fleetConfiguration: { clusters: ClusterConnection[]; pools: FleetPool[] } | null
  restartEnabled: boolean
  apmProfiles: APMIntegrationProfilesResponse | null
  monitorPacks: InfrastructureMonitorPacksResponse | null
  telemetryDiagnostics: TelemetryDiagnosticEntry[]
  incidentHealth: IncidentHealth
  scheduleHealth: ScenarioScheduleHealth | null
  scheduleHealthForbidden: boolean
  runCalendar: RunCalendarResponse | null
  calendarView: 'month' | 'week' | 'day'
  calendarFilter: string
  overallLabel: string
  overallAttention: boolean
  childSummaries: ChildPanelSummaries
}

function makeEntry(
  id: string,
  key: string,
  label: string,
  valueText: string,
  categoryId: MonitoringCategoryKey,
  cardId: string,
  options: { attention?: boolean; nonDefault?: boolean } = {},
): MonitoringConfiguredEntry {
  const attention = Boolean(options.attention)
  return {
    id,
    key,
    label,
    valueText,
    destinationId: categoryId,
    destinationTitle: cardId,
    canJump: true,
    nonDefault: Boolean(options.nonDefault ?? attention),
    unsaved: false,
    attention,
    categoryId,
    cardId,
  }
}

export function buildMonitoringConfiguredSummary(
  input: MonitoringConfiguredSummaryInput,
): MonitoringConfiguredSummary {
  const generators = input.inventory?.generators ?? []
  const connectedGenerators = generators.filter(g => g.status === 'connected').length
  const totalAvailableCapacity = generators.reduce((sum, g) => sum + (g.available_capacity ?? 0), 0)
  const totalActiveVUsers = generators.reduce((sum, g) => sum + (g.active_vusers ?? 0), 0)

  const checks = input.readiness?.checks ?? []
  const readyChecks = checks.filter(c => c.status === 'ready').length
  const failingChecks = checks.filter(c => !['ready', 'not_configured', 'not_reported', 'checking'].includes(c.status)).length
  const normalizedHealthStatus = input.health?.status?.trim().toLowerCase() ?? ''
  const controllerHealthAttention = Boolean(
    normalizedHealthStatus
    && !['healthy', 'ok', 'ready', 'running', 'active', 'connected', 'unknown', 'checking'].includes(normalizedHealthStatus),
  )

  const controlPlaneGroup: MonitoringConfiguredGroup = {
    id: 'control-plane',
    title: 'Control plane & readiness',
    entries: [
      makeEntry(
        'ctrl-api',
        'system-health',
        'Controller API',
        input.health?.status ? `${input.health.status}${input.health.version ? ` (${input.health.version})` : ''}` : 'Checking',
        'overview',
        'system-health',
        { attention: controllerHealthAttention },
      ),
      makeEntry(
        'ctrl-ws',
        'system-health',
        'WebSocket stream',
        `${input.connectionState}${typeof input.health?.ws_clients === 'number' ? ` · ${input.health.ws_clients} clients` : ''}`,
        'overview',
        'system-health',
        { attention: input.connectionState !== 'connected' },
      ),
      makeEntry(
        'ctrl-mode',
        'system-health',
        'Execution mode',
        input.inventory?.controller.execution_mode || 'Checking',
        'overview',
        'system-health',
      ),
      makeEntry(
        'ctrl-readiness',
        'production-readiness',
        'System readiness',
        input.readiness
          ? `${input.readiness.status} (${readyChecks}/${checks.length} ready)`
          : input.readinessFetchState === 'error'
            ? 'Unavailable'
            : 'Checking',
        'overview',
        'production-readiness',
        {
          attention:
            input.readinessFetchState === 'error'
            || input.readinessFetchState === 'stale'
            || failingChecks > 0
            || input.readiness?.status === 'degraded'
            || input.readiness?.status === 'not_ready',
        },
      ),
      makeEntry(
        'ctrl-services',
        'production-readiness',
        'Runtime services',
        input.servicesCount > 0 ? `${input.runningServicesCount}/${input.servicesCount} online` : 'Waiting for services',
        'overview',
        'production-readiness',
        { attention: input.servicesCount > 0 && input.runningServicesCount < input.servicesCount },
      ),
      makeEntry(
        'ctrl-parquet',
        'parquet-analysis',
        'Native analysis engine',
        input.nativeAnalysisAvailable ? 'Enabled (Parquet)' : 'Disabled or unavailable',
        'overview',
        'parquet-analysis',
      ),
    ],
  }

  const unackedFleetAlerts = (input.fleetAlerts ?? []).filter(a => !a.acknowledged).length
  const totalFleetAlerts = input.fleetAlerts?.length ?? 0
  const capacitySummary = fleetCapacitySummary(input.fleetCapacity, input.health)
  const capacityText = input.fleetCapacity && input.fleetCapacity.total_generators > 0
    ? `${input.fleetCapacity.available_slots.toLocaleString()} free / ${input.fleetCapacity.max_slots.toLocaleString()} max (${input.fleetCapacity.eligible_generators}/${input.fleetCapacity.total_generators} eligible)`
    : input.health?.capacity_availability
      ? `${(capacitySummary.effectiveAvailable ?? 0).toLocaleString()} available (${capacitySummary.eligibleLabel})`
      : input.fleetCapacity
        ? `${input.fleetCapacity.available_slots.toLocaleString()} free / ${input.fleetCapacity.max_slots.toLocaleString()} max (${input.fleetCapacity.eligible_generators}/${input.fleetCapacity.total_generators} eligible)`
        : input.inventory
          ? `${totalAvailableCapacity.toLocaleString()} available`
          : 'Checking'

  const fleetEntries: MonitoringConfiguredEntry[] = [
    makeEntry(
      'fleet-generators',
      'generators',
      'Generator pods',
      input.inventory
        ? `${connectedGenerators}/${generators.length} connected · ${totalActiveVUsers.toLocaleString()} active VUsers`
        : 'Checking',
      'fleet',
      'generators',
      { attention: generators.length > 0 && connectedGenerators < generators.length },
    ),
    makeEntry(
      'fleet-capacity',
      'capacity',
      'Effective capacity',
      capacityText,
      'fleet',
      'capacity',
    ),
    makeEntry(
      'fleet-alerts-entry',
      'fleet-alerts',
      'Placement alerts',
      input.fleetAlerts === null
        ? 'Feed unavailable'
        : totalFleetAlerts === 0
          ? 'Clear (0)'
          : `${totalFleetAlerts} active (${unackedFleetAlerts} unacknowledged)`,
      'fleet',
      'fleet-alerts',
      { attention: input.fleetAlerts === null || unackedFleetAlerts > 0 },
    ),
    makeEntry(
      'fleet-restart',
      'generators',
      'Pod restart capability',
      input.canManageSystem ? (input.restartEnabled ? 'Enabled' : 'Disabled') : 'Admin only',
      'fleet',
      'generators',
    ),
  ]

  if (input.canManageSystem && input.fleetConfiguration) {
    fleetEntries.push(
      makeEntry(
        'fleet-config',
        'generators',
        'Saved topology targets',
        `${input.fleetConfiguration.clusters.length} clusters · ${input.fleetConfiguration.pools.length} pools`,
        'fleet',
        'generators',
      ),
    )
  }
  if (input.canManageSystem) {
    fleetEntries.push(
      makeEntry(
        'fleet-audit-entry',
        'fleet-audit',
        'Recent fleet audit',
        `${input.fleetAuditEvents.length} recent events`,
        'fleet',
        'fleet-audit',
      ),
    )
  }

  const apmProfiles = input.apmProfiles?.profiles ?? []
  const apmConfigured = apmProfiles.filter(p => p.status === 'configured').length
  const apmUnavailable = apmProfiles.filter(p => ['unavailable', 'failed', 'error'].includes(p.status)).length
  const packs = input.monitorPacks?.packs ?? []
  const nativePacks = packs.filter(p => p.status === 'supported').length
  const contractPacks = packs.filter(p => p.status === 'integration_contract').length
  const previewPacks = packs.filter(p => p.status === 'preview').length

  const telemetryDanger = input.telemetryDiagnostics.filter(d => d.diagnostic.severity === 'danger').length
  const telemetryWarn = input.telemetryDiagnostics.filter(d => d.diagnostic.severity === 'warning').length

  const sourcesSummary = input.childSummaries.runMonitorSources
  const collectorSummary = input.childSummaries.collectors
  const elkSummary = input.childSummaries.elkConnections
  const dtSummary = input.childSummaries.dynatraceConnections
  const promSummary = input.childSummaries.prometheusConnections
  const evidenceSummary = input.childSummaries.platformEvidence
  const effectiveEvidenceAccess = input.globalObservers ?? evidenceSummary?.access
  const evidenceAttention = Boolean(effectiveEvidenceAccess === 'allowed' && evidenceSummary?.error)
  const evidenceValueText = effectiveEvidenceAccess === 'denied'
    ? 'Observer permission required'
    : effectiveEvidenceAccess === 'loading'
      ? 'Checking…'
      : evidenceSummary && evidenceSummary.access === 'allowed'
        ? evidenceSummary.error
          ? 'Error'
          : evidenceSummary.loaded
            ? `${evidenceSummary.seriesCount} series`
            : 'Ready on Telemetry'
        : 'Open Telemetry to query'

  const telemetryGroup: MonitoringConfiguredGroup = {
    id: 'telemetry',
    title: 'Telemetry & run sources',
    entries: [
      makeEntry(
        'tel-sources',
        'run-monitor-sources',
        'Run monitor sources',
        sourcesSummary
          ? sourcesSummary.status === 'no-project'
            ? 'No project selected'
            : sourcesSummary.status === 'checking'
              ? 'Checking…'
              : sourcesSummary.error
                ? 'Unavailable'
                : sourcesSummary.status === 'disabled'
                  ? 'Disabled for project'
                  : `${sourcesSummary.sourceCount} configured`
          : (input.projectId ? 'Inspect card' : 'No project selected'),
        'telemetry',
        'run-monitor-sources',
        { nonDefault: Boolean(sourcesSummary?.sourceCount), attention: Boolean(sourcesSummary?.error) },
      ),
      makeEntry(
        'tel-collectors',
        'collectors',
        'Monitoring Collectors',
        collectorSummary
          ? collectorSummary.noProject
            ? 'No project selected'
            : collectorSummary.error
              ? 'Unavailable'
              : collectorSummary.loading
                ? 'Loading…'
                : `${collectorSummary.online}/${collectorSummary.total} online${collectorSummary.stale ? ` · ${collectorSummary.stale} stale` : ''}${collectorSummary.offline ? ` · ${collectorSummary.offline} offline` : ''}${collectorSummary.pending ? ` · ${collectorSummary.pending} awaiting` : ''}`
          : (input.projectId ? 'Inspect card' : 'No project selected'),
        'telemetry',
        'collectors',
        {
          attention: Boolean(
            collectorSummary
            && !collectorSummary.noProject
            && (collectorSummary.error || collectorSummary.stale > 0 || collectorSummary.offline > 0),
          ),
        },
      ),
      makeEntry(
        'tel-apm',
        'apm-integrations',
        'APM integration profiles',
        input.apmProfiles
          ? `${apmConfigured}/${apmProfiles.length} configured${apmUnavailable > 0 ? ` (${apmUnavailable} unavailable)` : ''}`
          : 'Checking',
        'telemetry',
        'apm-integrations',
        { attention: apmUnavailable > 0 },
      ),
      makeEntry(
        'tel-packs',
        'monitor-packs',
        'Infrastructure packs',
        input.monitorPacks
          ? `${nativePacks} native · ${contractPacks} contracts${previewPacks > 0 ? ` · ${previewPacks} preview` : ''} (${packs.length} total)`
          : 'Checking',
        'telemetry',
        'monitor-packs',
      ),
      makeEntry(
        'tel-diag',
        'telemetry-diagnostics',
        'Diagnostic pipeline',
        input.telemetryDiagnostics.length === 0
          ? 'No active drops/samples'
          : `${telemetryDanger} danger · ${telemetryWarn} warning (${input.telemetryDiagnostics.length} samples)`,
        'telemetry',
        'telemetry-diagnostics',
        { attention: telemetryDanger > 0 || telemetryWarn > 0 },
      ),
      makeEntry(
        'tel-elk',
        'elk-connections',
        'Elastic connections',
        elkSummary
          ? elkSummary.noProject
            ? 'No project selected'
            : elkSummary.restricted
              ? 'Project editor/admin required'
              : elkSummary.loading
                ? 'Loading…'
                : elkSummary.error
                  ? 'Unavailable'
                  : `${elkSummary.enabled}/${elkSummary.total} enabled`
          : (input.projectId ? 'Inspect card' : 'No project selected'),
        'telemetry',
        'elk-connections',
        { attention: Boolean(!elkSummary?.noProject && !elkSummary?.restricted && elkSummary?.error) },
      ),
      makeEntry(
        'tel-dt',
        'dynatrace-connections',
        'Dynatrace connections',
        dtSummary
          ? dtSummary.noProject
            ? 'No project selected'
            : dtSummary.loading
              ? 'Loading…'
              : dtSummary.error
                ? 'Unavailable'
                : `${dtSummary.enabled}/${dtSummary.total} enabled`
          : (input.projectId ? 'Inspect card' : 'No project selected'),
        'telemetry',
        'dynatrace-connections',
        { attention: Boolean(dtSummary?.error) },
      ),
      makeEntry(
        'tel-prom',
        'prometheus-test-connections',
        'Prometheus test sources',
        promSummary
          ? promSummary.noProject
            ? 'No project selected'
            : promSummary.loading
              ? 'Loading…'
              : promSummary.error
                ? 'Unavailable'
                : `${promSummary.enabled}/${promSummary.total} enabled`
          : (input.projectId ? 'Inspect card' : 'No project selected'),
        'telemetry',
        'prometheus-test-connections',
        { attention: Boolean(promSummary?.error) },
      ),
      makeEntry(
        'tel-evidence',
        'target-evidence',
        'Platform metrics feed',
        evidenceValueText,
        'telemetry',
        'target-evidence',
        { attention: evidenceAttention },
      ),
    ],
  }

  const alertsGroup: MonitoringConfiguredGroup = {
    id: 'alerts',
    title: 'Alerts & incident policy',
    entries: [
      makeEntry(
        'alerts-overall',
        'monitoring.advisories',
        'Overall advisory state',
        input.overallLabel,
        'alerts',
        'monitoring.advisories',
        { attention: input.overallAttention },
      ),
      makeEntry(
        'alerts-sla',
        'threshold-alerts',
        'SLA incident state',
        input.incidentHealth.label,
        'alerts',
        'threshold-alerts',
        { attention: input.incidentHealth.severity === 'danger' || input.incidentHealth.severity === 'warning' },
      ),
      makeEntry(
        'alerts-fleet',
        'fleet-alerts',
        'Unacknowledged fleet alerts',
        input.fleetAlerts === null ? 'Unknown (feed unavailable)' : `${unackedFleetAlerts} open`,
        'alerts',
        'fleet-alerts',
        { attention: input.fleetAlerts === null || unackedFleetAlerts > 0 },
      ),
    ],
  }

  const sched = input.scheduleHealth
  const schedEval = evaluateScheduleHealth(sched, Date.now(), input.scheduleHealthForbidden)
  const slotsSummary = input.childSummaries.timeslots

  const scheduleEntries: MonitoringConfiguredEntry[] = [
    makeEntry(
      'sched-calendar',
      'run-calendar',
      'Calendar view & filter',
      `${input.calendarView} · ${input.calendarFilter} (${input.runCalendar?.events?.length ?? 0} loaded)`,
      'schedules',
      'run-calendar',
    ),
    makeEntry(
      'sched-timeslots',
      'monitoring.timeslots',
      'Capacity timeslots',
      slotsSummary
        ? slotsSummary.noProject
          ? 'No project selected'
          : slotsSummary.error
            ? 'Unavailable'
            : slotsSummary.loading
              ? 'Loading…'
              : `${slotsSummary.approved} approved · ${slotsSummary.pending} pending (${slotsSummary.total} total)`
        : (input.projectId ? 'Inspect calendar card' : 'No project selected'),
      'schedules',
      'run-calendar',
      { attention: Boolean(slotsSummary && (slotsSummary.error || slotsSummary.pending > 0)) },
    ),
  ]

  if (input.scheduleHealthForbidden) {
    scheduleEntries.push(
      makeEntry(
        'sched-restricted',
        'run-calendar',
        'Scheduler telemetry',
        'Observer permission required',
        'schedules',
        'run-calendar',
      ),
    )
  } else if (sched) {
    scheduleEntries.push(
      makeEntry(
        'sched-counts',
        'run-calendar',
        'Schedules enabled',
        `${schedEval.enabled} enabled / ${schedEval.configured} total`,
        'schedules',
        'run-calendar',
      ),
      makeEntry(
        'sched-due',
        'run-calendar',
        'Due & pending schedules',
        `${schedEval.due} due · ${schedEval.blocked} blocked · ${schedEval.pendingApproval} awaiting approval`,
        'schedules',
        'run-calendar',
        { attention: schedEval.due > 0 || schedEval.blocked > 0 || schedEval.pendingApproval > 0 },
      ),
      makeEntry(
        'sched-failures',
        'run-calendar',
        'Scheduler health',
        sched.storage_error
          ? `Storage error: ${sched.storage_error}`
          : sched.is_leader === false
            ? 'Standby controller response'
            : `${schedEval.failed} failures · ${schedEval.failedSweepCount} sweep errors · ${schedEval.staleSweepCount} stale · ${schedEval.missingSweepCount} missing sweeps`,
        'schedules',
        'run-calendar',
        {
          attention:
            Boolean(sched.storage_error)
            || sched.is_leader === false
            || schedEval.failed > 0
            || schedEval.failedSweepCount > 0
            || schedEval.staleSweepCount > 0
            || schedEval.missingSweepCount > 0,
        },
      ),
    )
  }

  const groups: MonitoringConfiguredGroup[] = [
    controlPlaneGroup,
    { id: 'fleet', title: 'Distributed fleet & capacity', entries: fleetEntries },
    telemetryGroup,
    alertsGroup,
    { id: 'schedules', title: 'Schedules & reservations', entries: scheduleEntries },
  ]

  const allEntries = groups.flatMap(g => g.entries)
  return {
    groups,
    totalCount: allEntries.length,
    attentionCount: allEntries.filter(e => e.attention).length,
  }
}

export function filterMonitoringConfiguredGroups(
  groups: MonitoringConfiguredGroup[],
  query: string,
  filterMode: MonitoringConfiguredFilterMode,
): MonitoringConfiguredGroup[] {
  const normalizedQuery = query.trim().toLowerCase()
  return groups
    .map(group => {
      const groupMatch = Boolean(normalizedQuery) && group.title.toLowerCase().includes(normalizedQuery)
      const entries = group.entries.filter(entry => {
        if (filterMode === 'attention' && !entry.attention) return false
        if (!normalizedQuery || groupMatch) return true
        return (
          entry.label.toLowerCase().includes(normalizedQuery)
          || entry.valueText.toLowerCase().includes(normalizedQuery)
          || entry.key.toLowerCase().includes(normalizedQuery)
        )
      })
      return { ...group, entries }
    })
    .filter(group => group.entries.length > 0)
}
