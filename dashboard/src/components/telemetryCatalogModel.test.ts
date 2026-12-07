import { describe, expect, it } from 'vitest'
import type { APMIntegrationProfile, InfrastructureMonitorPack } from '../types'
import {
  apmProfileStatusBadge,
  buildAPMProfileRowModel,
  buildMonitorPackRowModel,
  formatTelemetrySignalLabel,
  monitorPackTierBadge,
  type TelemetryCatalogContext,
} from './telemetryCatalogModel'

const baseProfile = (overrides: Partial<APMIntegrationProfile>): APMIntegrationProfile => ({
  id: 'opentelemetry',
  name: 'OpenTelemetry',
  status: 'available',
  capabilities: [],
  supported_signals: ['traces'],
  correlation_fields: ['traceparent'],
  setup_actions: [],
  ...overrides,
})

const basePack = (overrides: Partial<InfrastructureMonitorPack>): InfrastructureMonitorPack => ({
  id: 'cloudwatch',
  name: 'AWS CloudWatch',
  status: 'preview',
  source: 'collector jobs',
  resource_type: 'cloud',
  signals: ['approved one-minute metric summaries'],
  setup_actions: ['Configure an approved collector target and scoped identity; opt-in live cloud acceptance remains required.'],
  ...overrides,
})

const adminCtx: TelemetryCatalogContext = {
  currentHash: '#/monitoring?category=telemetry&projectId=proj-1&applicationId=app-1',
  projectId: 'proj-1',
  canManageSystem: true,
  canManageProjects: true,
  runMonitorSourcesEnabled: true,
  configuredSourcePacks: ['linux-hosts', 'jmx'],
  allowedCollectorPacks: ['linux-hosts', 'cloudwatch'],
  enabledMessagingPacks: ['kafka-offsets'],
}

describe('telemetryCatalogModel', () => {
  it.each([
    ['cpu_process_pct', 'Process CPU %'],
    ['cpu_free_pct', 'Free CPU %'],
    ['mem_process_mb', 'Process memory (MB)'],
    ['approved one-minute metric summaries', '1-min cloud metric summaries'],
    ['gc pause', 'GC pause'],
    ['jvm error rate', 'JVM error rate'],
    ['5xx rate', '5xx error rate'],
    ['custom_metric_name', 'Custom metric name'],
  ])('humanizes telemetry signal %s -> %s', (raw, expected) => {
    expect(formatTelemetrySignalLabel(raw)).toBe(expected)
  })

  it.each([
    ['configured', 'Configured', 'healthy'],
    ['unavailable', 'Unavailable', 'danger'],
    ['correlation_only', 'Correlation only', 'muted'],
    ['available', 'Setup required', 'warning'],
    ['supported', 'Setup required', 'warning'],
    ['beta_custom', 'beta_custom', 'muted'],
  ])('maps APM status %s', (status, label, tone) => {
    expect(apmProfileStatusBadge(status)).toEqual({ label, tone })
  })

  it.each([
    ['supported', 'Native support', 'healthy'],
    ['integration_contract', 'Integration contract', 'accent'],
    ['preview', 'Preview', 'warning'],
    ['experimental_alpha', 'experimental_alpha', 'muted'],
  ])('maps monitor pack tier %s', (status, label, tone) => {
    expect(monitorPackTierBadge(status)).toEqual({ label, tone })
  })

  it('routes all 5 APM profiles cleanly for admins and viewers', () => {
    const otelAdmin = buildAPMProfileRowModel(
      baseProfile({ id: 'opentelemetry', name: 'OpenTelemetry', status: 'configured', setup_actions: ['Enable APEXLOAD_OTEL_ENABLED'] }),
      adminCtx,
    )
    expect(otelAdmin.badge).toEqual({ label: 'Configured', tone: 'healthy' })
    expect(otelAdmin.actions.map(a => a.label)).toEqual(['Controller settings', 'OTLP trace guide'])
    expect(otelAdmin.actions[0]).toMatchObject({ kind: 'link' })
    if (otelAdmin.actions[0].kind === 'link') {
      expect(otelAdmin.actions[0].href).toContain('setting=platform')
      expect(otelAdmin.actions[0].href).toContain('projectId=proj-1')
    }

    const dtAdmin = buildAPMProfileRowModel(
      baseProfile({ id: 'dynatrace', name: 'Dynatrace', status: 'available' }),
      adminCtx,
    )
    expect(dtAdmin.actions.map(a => a.label)).toEqual(['Notification routes', 'Dynatrace capture'])

    const elasticAdmin = buildAPMProfileRowModel(
      baseProfile({ id: 'elastic', name: 'Elastic (ELK)', status: 'available', supported_signals: ['logs', 'numeric_log_fields'] }),
      adminCtx,
    )
    expect(elasticAdmin.signals).toEqual(['Logs', 'Numeric log fields'])
    expect(elasticAdmin.actions).toEqual([
      expect.objectContaining({ kind: 'link', label: 'Elastic capture' }),
      expect.objectContaining({ kind: 'launch-source', label: 'Add monitor source', pack: 'elastic' }),
    ])

    const viewerCtx: TelemetryCatalogContext = {
      projectId: 'proj-1',
      canManageSystem: false,
      canManageProjects: false,
      runMonitorSourcesEnabled: false,
    }
    expect(buildAPMProfileRowModel(baseProfile({ id: 'datadog', name: 'Datadog' }), viewerCtx).actions[0].label).toBe('Monitoring integrations guide')
    expect(buildAPMProfileRowModel(baseProfile({ id: 'dynatrace', name: 'Dynatrace' }), viewerCtx).actions.map(a => a.label)).toEqual(['View connections', 'Dynatrace guide'])
    expect(buildAPMProfileRowModel(baseProfile({ id: 'elastic', name: 'Elastic (ELK)' }), viewerCtx).actions.map(a => a.label)).toEqual(['View connections', 'Elastic guide'])
  })

  it('routes every built-in and custom Monitor Pack with live bindings and role-aware CTAs', () => {
    const cloudwatch = buildMonitorPackRowModel(basePack({ id: 'cloudwatch', name: 'AWS CloudWatch', status: 'preview' }), adminCtx)
    expect(cloudwatch.signals).toEqual(['1-min cloud metric summaries'])
    expect(cloudwatch.allowedCollectorCount).toBe(1)
    expect(cloudwatch.actions.map(a => a.label)).toEqual(['Add monitor source', 'Register Collector', 'Cloud targets'])

    const azure = buildMonitorPackRowModel(basePack({ id: 'azure-monitor', name: 'Azure Monitor', status: 'preview' }), adminCtx)
    expect(azure.actions.map(a => a.label)).toEqual(['Add monitor source', 'Register Collector', 'Prometheus test monitoring'])

    const k8s = buildMonitorPackRowModel(basePack({ id: 'kubernetes', name: 'Kubernetes', status: 'supported', setup_actions: [] }), adminCtx)
    expect(k8s.actions).toEqual([
      expect.objectContaining({ kind: 'switch-category', label: 'Open Fleet', categoryId: 'fleet' }),
      expect.objectContaining({ kind: 'link', label: 'Connect cluster' }),
    ])

    const jvm = buildMonitorPackRowModel(basePack({ id: 'jvm', name: 'JVM', status: 'integration_contract' }), adminCtx)
    expect(jvm.activeSourceCount).toBe(1)
    expect(jvm.actions[0]).toMatchObject({ kind: 'launch-source', label: 'Add JMX source', pack: 'jmx' })

    const db = buildMonitorPackRowModel(basePack({ id: 'database', name: 'Database', status: 'integration_contract' }), adminCtx)
    expect(db.actions[0]).toMatchObject({ kind: 'launch-source', label: 'Add JDBC source', pack: 'jdbc' })

    const gpu = buildMonitorPackRowModel(basePack({ id: 'gpu-inference', name: 'GPU Inference Serving', status: 'supported' }), adminCtx)
    expect(gpu.actions[0]).toMatchObject({ kind: 'launch-source', label: 'Add Prometheus source', pack: 'prometheus-query' })

    const brokers = buildMonitorPackRowModel(basePack({ id: 'queue-brokers', name: 'Queue Brokers', status: 'supported' }), adminCtx)
    expect(brokers.actions[0]).toMatchObject({ kind: 'launch-source', label: 'Add monitor source', pack: 'kafka-offsets' })

    const custom = buildMonitorPackRowModel(basePack({ id: 'custom-beta', name: 'Custom Beta', status: 'experimental_alpha', signals: ['ops'] }), {
      projectId: 'proj-1',
      canManageSystem: false,
      canManageProjects: false,
      runMonitorSourcesEnabled: false,
    })
    expect(custom.badge).toEqual({ label: 'experimental_alpha', tone: 'muted' })
    expect(custom.actions).toEqual([
      expect.objectContaining({ kind: 'link', label: 'Monitoring integrations guide' }),
    ])
  })
})
