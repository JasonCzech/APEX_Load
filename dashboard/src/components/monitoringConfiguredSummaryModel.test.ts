import { describe, expect, it } from 'vitest'
import {
  buildMonitoringConfiguredSummary,
  evaluateScheduleHealth,
  filterMonitoringConfiguredGroups,
  SCHEDULE_SWEEP_STALE_MS,
  type MonitoringConfiguredSummaryInput,
} from './monitoringConfiguredSummaryModel'
import {
  getMonitorCardHelp,
  MONITOR_CATEGORIES,
  MONITORING_CARD_HELP,
  MONITORING_CATEGORY_HELP,
} from './monitoringHelpCatalog'
import { SETTINGS_DESTINATIONS } from './settingsNavigation'

function baseInput(overrides: Partial<MonitoringConfiguredSummaryInput> = {}): MonitoringConfiguredSummaryInput {
  return {
    projectId: 'project-1',
    projectName: 'Checkout',
    canManageSystem: true,
    canManageProjects: true,
    connectionState: 'connected',
    health: { status: 'ok', version: '2.0.0', ws_clients: 3, test_count: 1 },
    inventory: {
      execution_mode: 'distributed',
      controller: { id: 'ctrl-1', status: 'healthy', address: ':8080', version: '2.0.0', execution_mode: 'distributed' },
      data_platform: { metadata_store: 'sqlite', archive_backend: 'local', cache_backend: 'memory', metrics_retention: '30d' },
      generators: [
        {
          target: 'gen-1:9090',
          generator_id: 'gen-1',
          status: 'connected',
          available_capacity: 5000,
          active_vusers: 120,
          cpu_percent: 25,
          memory_bytes: 1024,
          goroutine_count: 50,
          cpu_limit_cores: 2,
          memory_limit_bytes: 2048,
          max_vusers: 5000,
        },
      ],
    },
    readiness: {
      status: 'ready',
      generated_at: '2026-11-20T00:00:00Z',
      checks: [{ name: 'database', status: 'ready', message: 'OK' }],
    },
    readinessFetchState: 'loaded',
    servicesCount: 2,
    runningServicesCount: 2,
    nativeAnalysisAvailable: true,
    fleetCapacity: {
      project_id: 'project-1',
      total_generators: 1,
      eligible_generators: 1,
      active_slots: 120,
      available_slots: 4880,
      reserved_slots: 0,
      max_slots: 5000,
      compatible_features: [],
      rejection_reasons: [],
    },
    fleetAlerts: [],
    fleetAuditEvents: [],
    fleetConfiguration: null,
    restartEnabled: true,
    apmProfiles: {
      generated_at: '2026-11-20T00:00:00Z',
      configured_count: 1,
      generic_correlation: { status: 'ready', propagation: 'W3C trace-context', correlation_fields: [] },
      profiles: [
        { id: 'otel', name: 'OpenTelemetry', status: 'configured', capabilities: [], supported_signals: [], correlation_fields: [], evidence: [], setup_actions: [] },
      ],
    },
    monitorPacks: {
      generated_at: '2026-11-20T00:00:00Z',
      packs: [
        { id: 'linux', name: 'Linux', status: 'supported', source: 'prometheus', resource_type: 'host', signals: [] },
        { id: 'cloudwatch', name: 'AWS CloudWatch', status: 'preview', source: 'prometheus', resource_type: 'aws', signals: [] },
      ],
    },
    telemetryDiagnostics: [],
    incidentHealth: { label: 'Clear', severity: 'healthy', summary: 'No active breaches.' },
    scheduleHealth: {
      total: 4,
      enabled: 3,
      due: 1,
      blocked: 0,
      failed: 0,
      pending_approval: 2,
      is_leader: true,
      execution_plan_total: 2,
      execution_plan_enabled: 2,
      execution_plan_due: 0,
      one_time_scheduled: 1,
      one_time_due: 1,
    },
    scheduleHealthForbidden: false,
    runCalendar: null,
    calendarView: 'week',
    calendarFilter: 'all',
    overallLabel: 'All systems operational',
    overallAttention: false,
    childSummaries: {
      runMonitorSources: { status: 'enabled', sourceCount: 3, collectorCount: 1 },
      collectors: { total: 2, online: 1, stale: 1, offline: 0, pending: 0, loading: false, error: '' },
      elkConnections: { total: 1, enabled: 1, loading: false, error: '' },
      dynatraceConnections: { total: 1, enabled: 0, loading: false, error: '' },
      prometheusConnections: { total: 2, enabled: 2, loading: false, error: '' },
      timeslots: { total: 2, approved: 1, pending: 1, loading: false, error: '' },
      platformEvidence: { loaded: true, seriesCount: 4, error: '', access: 'allowed' },
    },
    ...overrides,
  }
}

describe('monitoringConfiguredSummaryModel', () => {
  it('keeps monitoringHelpCatalog in parity with MONITOR_CATEGORIES and SETTINGS_DESTINATIONS', () => {
    const validSettingsIds = new Set(SETTINGS_DESTINATIONS.map(dest => dest.id))

    for (const category of MONITOR_CATEGORIES) {
      const catHelp = MONITORING_CATEGORY_HELP[category.id]
      expect(catHelp, `Missing MONITORING_CATEGORY_HELP for ${category.id}`).toBeDefined()
      for (const rel of catHelp.relatedSettings) {
        expect(validSettingsIds.has(rel.id), `Invalid setting id "${rel.id}" on category "${category.id}"`).toBe(true)
      }
      for (const cardId of category.cardIds) {
        expect(getMonitorCardHelp(cardId), `Missing card help for "${cardId}"`).toBeDefined()
      }
    }
    expect(getMonitorCardHelp('target-evidence')).toBeDefined()

    for (const [key, entry] of Object.entries(MONITORING_CARD_HELP)) {
      for (const rel of entry.relatedSettings) {
        expect(validSettingsIds.has(rel.id), `Invalid setting id "${rel.id}" on card help "${key}"`).toBe(true)
      }
    }
  })

  it('evaluates scheduleHealth edge conditions with the same parity as MonitoringPage', () => {
    const now = Date.UTC(2026, 10, 20, 12, 0, 0)
    const freshIso = new Date(now - 30_000).toISOString()
    const staleIso = new Date(now - SCHEDULE_SWEEP_STALE_MS - 1_000).toISOString()

    expect(evaluateScheduleHealth({
      total: 2, enabled: 2, due: 0, blocked: 0, failed: 0, pending_approval: 0,
      storage_error: 'sqlite locked', is_leader: true,
    }, now)).toMatchObject({ severity: 'danger', label: 'storage error' })

    expect(evaluateScheduleHealth({
      total: 2, enabled: 2, due: 0, blocked: 0, failed: 0, pending_approval: 0,
      is_leader: false,
    }, now)).toMatchObject({ severity: 'danger', label: 'standby response' })

    expect(evaluateScheduleHealth({
      total: 1, enabled: 1, due: 0, blocked: 0, failed: 0, pending_approval: 0,
      is_leader: true,
      sweeps: { scheduler: { last_sweep_at: freshIso, last_error: 'leader lease lost' } },
    }, now)).toMatchObject({ severity: 'danger', label: '1 sweep failed' })

    expect(evaluateScheduleHealth({
      total: 1, enabled: 1, due: 0, blocked: 0, failed: 0, pending_approval: 0,
      execution_plan_blocked: 1, is_leader: true,
      sweeps: { scenario: { last_sweep_at: freshIso } },
    }, now)).toMatchObject({ severity: 'danger', label: '1 plan blocked' })

    expect(evaluateScheduleHealth({
      total: 1, enabled: 1, due: 0, blocked: 0, failed: 0, pending_approval: 0,
      is_leader: true,
      sweeps: { scenario: { last_sweep_at: staleIso } },
    }, now)).toMatchObject({ severity: 'warning', label: '1 sweep stale' })

    expect(evaluateScheduleHealth({
      total: 1, enabled: 1, due: 0, blocked: 0, failed: 0, pending_approval: 0,
      is_leader: true,
      sweeps: {},
    }, now)).toMatchObject({ severity: 'warning', label: '1 sweep pending' })
  })

  it('flags readiness degraded/not_ready when top-level checks are empty and surfaces restricted/checking child states', () => {
    const degradedSummary = buildMonitoringConfiguredSummary(baseInput({
      readiness: { status: 'degraded', generated_at: '2026-11-20T00:00:00Z', checks: [] },
      childSummaries: {
        runMonitorSources: { status: 'checking', sourceCount: 0, collectorCount: 0 },
        collectors: { total: 1, online: 0, stale: 0, offline: 0, pending: 1, loading: false, error: '' },
        elkConnections: { total: 0, enabled: 0, loading: false, error: '', restricted: true },
        dynatraceConnections: { total: 0, enabled: 0, loading: false, error: '', noProject: true },
        prometheusConnections: { total: 0, enabled: 0, loading: false, error: 'rpc timeout' },
        timeslots: { total: 0, approved: 0, pending: 0, loading: false, error: '', noProject: true },
        platformEvidence: { loaded: false, seriesCount: 0, error: '', access: 'denied' },
      },
    }))

    const cp = degradedSummary.groups.find(g => g.id === 'control-plane')!
    const readinessEntry = cp.entries.find(e => e.id === 'ctrl-readiness')!
    expect(readinessEntry.valueText).toBe('degraded (0/0 ready)')
    expect(readinessEntry.attention).toBe(true)

    const telemetry = degradedSummary.groups.find(g => g.id === 'telemetry')!
    expect(telemetry.entries.find(e => e.id === 'tel-sources')?.valueText).toBe('Checking…')
    expect(telemetry.entries.find(e => e.id === 'tel-collectors')?.valueText).toBe('0/1 online · 1 awaiting')
    expect(telemetry.entries.find(e => e.id === 'tel-collectors')?.attention).toBe(false)
    expect(telemetry.entries.find(e => e.id === 'tel-elk')?.valueText).toBe('Project editor/admin required')
    expect(telemetry.entries.find(e => e.id === 'tel-dt')?.valueText).toBe('No project selected')
    expect(telemetry.entries.find(e => e.id === 'tel-prom')?.valueText).toBe('Unavailable')
    expect(telemetry.entries.find(e => e.id === 'tel-prom')?.attention).toBe(true)
    expect(telemetry.entries.find(e => e.id === 'tel-evidence')?.valueText).toBe('Observer permission required')

    const schedules = degradedSummary.groups.find(g => g.id === 'schedules')!
    expect(schedules.entries.find(e => e.id === 'sched-timeslots')?.valueText).toBe('No project selected')

    const blockedOnlySummary = buildMonitoringConfiguredSummary(baseInput({
      scheduleHealth: {
        total: 1,
        enabled: 1,
        due: 0,
        blocked: 1,
        failed: 0,
        pending_approval: 0,
        is_leader: true,
        sweeps: { scenario: { last_sweep_at: new Date().toISOString() } },
      },
      childSummaries: {
        ...baseInput().childSummaries,
        collectors: { total: 0, online: 0, stale: 0, offline: 0, pending: 0, loading: false, error: '', noProject: true },
      },
    }))
    const blockedSchedules = blockedOnlySummary.groups.find(g => g.id === 'schedules')!
    expect(blockedSchedules.entries.find(e => e.id === 'sched-due')?.attention).toBe(true)
    expect(blockedSchedules.entries.find(e => e.id === 'sched-failures')?.attention).toBe(false)
    expect(blockedOnlySummary.groups.find(g => g.id === 'telemetry')?.entries.find(e => e.id === 'tel-collectors')?.valueText).toBe('No project selected')
    expect(blockedOnlySummary.groups.find(g => g.id === 'telemetry')?.entries.find(e => e.id === 'tel-collectors')?.attention).toBe(false)

    // Unvisited project-scoped cards report "No project selected" when !projectId
    const noProjectUnvisited = buildMonitoringConfiguredSummary(baseInput({
      projectId: undefined,
      projectName: undefined,
      childSummaries: {},
    }))
    const noProjTelemetry = noProjectUnvisited.groups.find(g => g.id === 'telemetry')!
    expect(noProjTelemetry.entries.find(e => e.id === 'tel-sources')?.valueText).toBe('No project selected')
    expect(noProjTelemetry.entries.find(e => e.id === 'tel-collectors')?.valueText).toBe('No project selected')
    expect(noProjTelemetry.entries.find(e => e.id === 'tel-elk')?.valueText).toBe('No project selected')
    expect(noProjTelemetry.entries.find(e => e.id === 'tel-dt')?.valueText).toBe('No project selected')
    expect(noProjTelemetry.entries.find(e => e.id === 'tel-prom')?.valueText).toBe('No project selected')
    expect(noProjectUnvisited.groups.find(g => g.id === 'schedules')?.entries.find(e => e.id === 'sched-timeslots')?.valueText).toBe('No project selected')

    const notReadySummary = buildMonitoringConfiguredSummary(baseInput({
      readiness: { status: 'not_ready', generated_at: '2026-11-20T00:00:00Z', checks: [] },
    }))
    const notReadyEntry = notReadySummary.groups.find(g => g.id === 'control-plane')!.entries.find(e => e.id === 'ctrl-readiness')!
    expect(notReadyEntry.valueText).toBe('not_ready (0/0 ready)')
    expect(notReadyEntry.attention).toBe(true)

    // Real controller /api/v1/system/health status="healthy" is healthy (not Attention); degraded/unhealthy flag Attention.
    const liveHealthy = buildMonitoringConfiguredSummary(baseInput({
      health: {
        status: 'healthy',
        version: '2.0.0',
        ws_clients: 1,
        test_count: 0,
        capacity_availability: {
          effective_available_generators: 12,
          configured_available_generators: 12,
          source: 'configured',
        },
      },
      fleetCapacity: null,
      inventory: null,
    }))
    const healthyApiEntry = liveHealthy.groups.find(g => g.id === 'control-plane')!.entries.find(e => e.id === 'ctrl-api')!
    expect(healthyApiEntry.attention).toBe(false)
    expect(liveHealthy.groups.find(g => g.id === 'fleet')!.entries.find(e => e.id === 'fleet-capacity')!.valueText).toBe('12 available (12 configured)')

    const degradedApi = buildMonitoringConfiguredSummary(baseInput({
      health: { status: 'degraded', version: '2.0.0', ws_clients: 1, test_count: 0 },
      fleetCapacity: null,
      inventory: null,
    }))
    expect(degradedApi.groups.find(g => g.id === 'control-plane')!.entries.find(e => e.id === 'ctrl-api')!.attention).toBe(true)
    expect(degradedApi.groups.find(g => g.id === 'fleet')!.entries.find(e => e.id === 'fleet-capacity')!.valueText).toBe('Checking')
  })
  it('builds all 5 operational groups including hidden scheduleHealth and child summaries', () => {
    const summary = buildMonitoringConfiguredSummary(baseInput())
    expect(summary.groups.map(group => group.id)).toEqual([
      'control-plane',
      'fleet',
      'telemetry',
      'alerts',
      'schedules',
    ])

    const telemetry = summary.groups.find(group => group.id === 'telemetry')!
    expect(telemetry.entries.find(e => e.id === 'tel-sources')?.valueText).toBe('3 configured')
    expect(telemetry.entries.find(e => e.id === 'tel-collectors')?.valueText).toBe('1/2 online · 1 stale')
    expect(telemetry.entries.find(e => e.id === 'tel-collectors')?.attention).toBe(true)
    expect(telemetry.entries.find(e => e.id === 'tel-packs')?.valueText).toBe('1 native · 0 contracts · 1 preview (2 total)')

    const alerts = summary.groups.find(group => group.id === 'alerts')!
    expect(alerts.entries.find(e => e.id === 'alerts-overall')?.key).toBe('monitoring.advisories')
    expect(alerts.entries.find(e => e.id === 'alerts-overall')?.cardId).toBe('monitoring.advisories')

    const sourceErrSummary = buildMonitoringConfiguredSummary(baseInput({
      childSummaries: {
        ...baseInput().childSummaries,
        runMonitorSources: { status: 'enabled', sourceCount: 0, collectorCount: 0, error: 'monitor source fetch failed' },
      },
    }))
    const errSourcesEntry = sourceErrSummary.groups.find(g => g.id === 'telemetry')?.entries.find(e => e.id === 'tel-sources')
    expect(errSourcesEntry?.valueText).toBe('Unavailable')
    expect(errSourcesEntry?.attention).toBe(true)

    const schedules = summary.groups.find(group => group.id === 'schedules')!
    expect(schedules.entries.find(e => e.id === 'sched-counts')?.valueText).toBe('5 enabled / 7 total')
    expect(schedules.entries.find(e => e.id === 'sched-due')?.valueText).toBe('2 due · 0 blocked · 2 awaiting approval')
    expect(schedules.entries.find(e => e.id === 'sched-timeslots')?.valueText).toBe('1 approved · 1 pending (2 total)')
    expect(summary.attentionCount).toBeGreaterThan(0)
  })

  it('filters entries by search query and attention mode', () => {
    const summary = buildMonitoringConfiguredSummary(baseInput())
    const attentionOnly = filterMonitoringConfiguredGroups(summary.groups, '', 'attention')
    expect(attentionOnly.every(g => g.entries.every(e => e.attention))).toBe(true)

    const matched = filterMonitoringConfiguredGroups(summary.groups, 'collector', 'all')
    expect(matched).toHaveLength(1)
    expect(matched[0].id).toBe('telemetry')
    expect(matched[0].entries.some(e => e.id === 'tel-collectors')).toBe(true)
  })

  it('shows observer restriction instead of scheduler counts when scheduleHealthForbidden', () => {
    const summary = buildMonitoringConfiguredSummary(baseInput({
      scheduleHealth: null,
      scheduleHealthForbidden: true,
    }))
    const schedules = summary.groups.find(group => group.id === 'schedules')!
    expect(schedules.entries.some(e => e.id === 'sched-restricted')).toBe(true)
    expect(schedules.entries.find(e => e.id === 'sched-counts')).toBeUndefined()
  })

  it('hides fleet-config when canManageSystem is false and lets live globalObservers override stale platformEvidence', () => {
    const populatedConfig = {
      clusters: [{ id: 'c1', name: 'k8s-prod', kind: 'eks' } as never],
      pools: [{ id: 'p1', name: 'default-pool', cloud_provider: 'kubernetes', status: 'active' } as never],
    }
    const adminSummary = buildMonitoringConfiguredSummary(baseInput({
      canManageSystem: true,
      fleetConfiguration: populatedConfig,
    }))
    expect(adminSummary.groups.find(g => g.id === 'fleet')?.entries.find(e => e.id === 'fleet-config')?.valueText).toBe('1 clusters · 1 pools')

    const memberSummary = buildMonitoringConfiguredSummary(baseInput({
      canManageSystem: false,
      fleetConfiguration: populatedConfig,
    }))
    expect(memberSummary.groups.find(g => g.id === 'fleet')?.entries.find(e => e.id === 'fleet-config')).toBeUndefined()

    const deniedOverridesLoaded = buildMonitoringConfiguredSummary(baseInput({
      globalObservers: 'denied',
      childSummaries: {
        ...baseInput().childSummaries,
        platformEvidence: { access: 'allowed', loaded: true, seriesCount: 4, error: 'stale error' },
      },
    }))
    const deniedEvidence = deniedOverridesLoaded.groups.find(g => g.id === 'telemetry')?.entries.find(e => e.id === 'tel-evidence')
    expect(deniedEvidence?.valueText).toBe('Observer permission required')
    expect(deniedEvidence?.attention).toBe(false)

    const loadingGlobal = buildMonitoringConfiguredSummary(baseInput({
      globalObservers: 'loading',
      childSummaries: { ...baseInput().childSummaries, platformEvidence: undefined },
    }))
    const loadingEvidence = loadingGlobal.groups.find(g => g.id === 'telemetry')?.entries.find(e => e.id === 'tel-evidence')
    expect(loadingEvidence?.valueText).toBe('Checking…')
    expect(loadingEvidence?.attention).toBe(false)

    const allowedOverridesStaleDenied = buildMonitoringConfiguredSummary(baseInput({
      globalObservers: 'allowed',
      childSummaries: {
        ...baseInput().childSummaries,
        platformEvidence: { access: 'denied', loaded: false, seriesCount: 0, error: '' },
      },
    }))
    const allowedEvidence = allowedOverridesStaleDenied.groups.find(g => g.id === 'telemetry')?.entries.find(e => e.id === 'tel-evidence')
    expect(allowedEvidence?.valueText).toBe('Open Telemetry to query')
    expect(allowedEvidence?.attention).toBe(false)

    const restrictedAndCapErr = buildMonitoringConfiguredSummary(baseInput({
      childSummaries: {
        ...baseInput().childSummaries,
        runMonitorSources: { status: 'error', sourceCount: 0, collectorCount: 0, error: 'capabilities unavailable' },
        elkConnections: { total: 1, enabled: 1, loading: false, error: 'stale error', restricted: true, noProject: false },
      },
    }))
    const capErrEntry = restrictedAndCapErr.groups.find(g => g.id === 'telemetry')?.entries.find(e => e.id === 'tel-sources')
    expect(capErrEntry?.valueText).toBe('Unavailable')
    expect(capErrEntry?.attention).toBe(true)
    const restrictedElk = restrictedAndCapErr.groups.find(g => g.id === 'telemetry')?.entries.find(e => e.id === 'tel-elk')
    expect(restrictedElk?.valueText).toBe('Project editor/admin required')
    expect(restrictedElk?.attention).toBe(false)
  })
})
