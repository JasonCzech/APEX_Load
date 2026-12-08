import type { APMIntegrationProfile, InfrastructureMonitorPack } from '../types'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { settingsHref } from './settingsNavigation'

export type TelemetryStatusTone = 'healthy' | 'accent' | 'warning' | 'danger' | 'muted'

export interface TelemetryCatalogBadge {
  label: string
  tone: TelemetryStatusTone
}

export type TelemetryCatalogAction =
  | { kind: 'link'; label: string; ariaLabel?: string; href: string }
  | { kind: 'launch-source'; label: string; ariaLabel?: string; pack: string }
  | { kind: 'register-collector'; label: string; ariaLabel?: string; pack: string }
  | { kind: 'jump-card'; label: string; ariaLabel?: string; cardId: string }
  | { kind: 'switch-category'; label: string; ariaLabel?: string; categoryId: 'fleet' }

export interface TelemetryCatalogContext {
  currentHash?: string
  projectId?: string
  canManageSystem: boolean
  canManageProjects: boolean
  runMonitorSourcesEnabled: boolean
  configuredSourcePacks?: readonly string[]
  allowedCollectorPacks?: readonly string[]
  enabledMessagingPacks?: readonly string[]
}

export interface APMProfileRowModel {
  id: string
  name: string
  subtitle: string
  badge: TelemetryCatalogBadge
  signals: string[]
  requirementText: string
  actions: TelemetryCatalogAction[]
}

export interface MonitorPackRowModel {
  id: string
  name: string
  subtitle: string
  badge: TelemetryCatalogBadge
  signals: string[]
  prerequisiteText: string
  activeSourceCount: number
  allowedCollectorCount: number
  actions: TelemetryCatalogAction[]
}

const SIGNAL_LABEL_MAP: Record<string, string> = {
  cpu: 'CPU',
  cpu_process_pct: 'Process CPU %',
  cpu_free_pct: 'Free CPU %',
  mem_process_mb: 'Process memory (MB)',
  net_sent_kbps: 'Network sent (KB/s)',
  net_recv_kbps: 'Network received (KB/s)',
  disk_read_kbps: 'Disk read (KB/s)',
  disk_write_kbps: 'Disk write (KB/s)',
  'approved one-minute metric summaries': '1-min cloud metric summaries',
  'gc pause': 'GC pause',
  'jvm error rate': 'JVM error rate',
  '5xx rate': '5xx error rate',
  'KV-cache usage': 'KV-cache usage',
  'HBM memory bandwidth': 'HBM memory bandwidth',
  'server prefill/decode latency': 'Prefill/decode latency',
  numeric_log_fields: 'Numeric log fields',
  resource_samples: 'Resource samples',
  interval_summaries: 'Interval summaries',
  server_telemetry: 'Server telemetry',
  correlation_headers: 'Correlation headers',
  traces: 'Traces',
  transactions: 'Transactions',
  errors: 'Errors',
  logs: 'Logs',
}

const APM_SUBTITLES: Record<string, string> = {
  opentelemetry: 'Native OTLP span export & W3C traceparent',
  dynatrace: 'Events API v2 webhooks & Grail trace correlation',
  elastic: 'Controller & collector log, error & aggregation capture',
  datadog: 'OTLP collector route & trace correlation',
  newrelic: 'OTLP collector route & entity correlation',
}

const PACK_SUBTITLES: Record<string, string> = {
  cloudwatch: 'Signed collector job · Cloud',
  'azure-monitor': 'Signed collector job · Cloud',
  kubernetes: 'Fleet & generator inventory · Cluster',
  'linux-hosts': 'Host resource agent · Host',
  jvm: 'JMX collector & jvm.* metrics · Runtime',
  database: 'JDBC collector & db.* / oracle.db.* · Database',
  'web-server': 'Protocol server telemetry & web.* metrics · Service',
  'queue-brokers': 'Messaging telemetry & queue.*/broker.* metrics · Messaging',
  'gpu-inference': 'Curated Prometheus inference packs & Azure OpenAI · GPU',
}

const PACK_DEFAULT_PREREQUISITES: Record<string, string> = {
  kubernetes: 'Automatically populated from controller and generator inventory.',
  'linux-hosts': 'Bind a Linux Hosts collector or linux-hosts run monitor source to capture host telemetry.',
}

const MONITOR_SOURCE_PACK_SET = new Set([
  'linux-hosts',
  'go-runtime',
  'prometheus',
  'ssh-linux',
  'otel-metrics',
  'jmx',
  'jdbc',
  'cloudwatch',
  'azure-monitor',
  'dynatrace',
  'prometheus-query',
  'elastic',
])

export function formatTelemetrySignalLabel(signal: string): string {
  const trimmed = signal.trim()
  if (!trimmed) return ''
  const mapped = SIGNAL_LABEL_MAP[trimmed] ?? SIGNAL_LABEL_MAP[trimmed.toLowerCase()]
  if (mapped) return mapped
  const spaced = trimmed.replace(/_/g, ' ')
  return spaced.charAt(0).toUpperCase() + spaced.slice(1)
}

export function apmProfileStatusBadge(status: string): TelemetryCatalogBadge {
  switch (status) {
    case 'configured':
      return { label: 'Configured', tone: 'healthy' }
    case 'unavailable':
    case 'failed':
    case 'error':
      return { label: 'Unavailable', tone: 'danger' }
    case 'correlation_only':
      return { label: 'Correlation only', tone: 'muted' }
    case 'available':
    case 'supported':
      return { label: 'Setup required', tone: 'warning' }
    default:
      return { label: status || 'Unknown', tone: 'muted' }
  }
}

export function monitorPackTierBadge(status: string): TelemetryCatalogBadge {
  switch (status) {
    case 'supported':
      return { label: 'Native support', tone: 'healthy' }
    case 'integration_contract':
      return { label: 'Integration contract', tone: 'accent' }
    case 'preview':
      return { label: 'Preview', tone: 'warning' }
    default:
      return { label: status || 'Unknown', tone: 'muted' }
  }
}

function summarizeSignals(rawSignals?: readonly string[]): string[] {
  if (!rawSignals?.length) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const signal of rawSignals) {
    const label = formatTelemetrySignalLabel(signal)
    if (label && !seen.has(label)) {
      seen.add(label)
      out.push(label)
    }
  }
  return out
}

const TELEMETRY_DOC_HASHES = {
  telemetry: '#/docs?guide=admin-guide&article=telemetry',
  dynatrace: '#/docs?guide=user-guide&article=dynatrace',
  'dynatrace-monitoring': '#/docs?guide=user-guide&article=dynatrace-monitoring',
  'elastic-monitoring': '#/docs?guide=user-guide&article=elastic-monitoring',
  'native-analytics': '#/docs?guide=user-guide&article=native-analytics',
  'monitoring-governance': '#/docs?guide=user-guide&article=monitoring-governance',
  'prometheus-monitoring': '#/docs?guide=user-guide&article=prometheus-monitoring',
  messaging: '#/docs?guide=user-guide&article=messaging',
} as const

type TelemetryDocKey = keyof typeof TELEMETRY_DOC_HASHES

function telemetryDocHref(article: TelemetryDocKey, currentHash?: string): string {
  return preserveWorkspaceScopeHref(TELEMETRY_DOC_HASHES[article], currentHash ?? '')
}

function firstRequirementLine(items?: readonly string[]): string {
  const clean = items?.map(item => item.trim()).filter(Boolean) ?? []
  return clean[0] ?? ''
}

function normalizedMatchesForPack(packId: string, enabledMessagingPacks?: readonly string[]): Set<string> {
  const keys = new Set<string>([packId])
  if (packId === 'jvm') keys.add('jmx')
  if (packId === 'database') keys.add('jdbc')
  if (packId === 'gpu-inference') {
    keys.add('prometheus-query')
    keys.add('prometheus')
    keys.add('azure-monitor')
  }
  if (packId === 'queue-brokers') {
    keys.add('prometheus')
    for (const pack of enabledMessagingPacks ?? ['kafka-offsets', 'servicebus-runtime', 'solace-semp']) {
      keys.add(pack)
    }
  }
  return keys
}

export function buildAPMProfileRowModel(
  profile: APMIntegrationProfile,
  ctx: TelemetryCatalogContext,
): APMProfileRowModel {
  const isAdmin = ctx.canManageSystem || ctx.canManageProjects
  const signals = summarizeSignals(profile.supported_signals)
  const requirementText =
    firstRequirementLine(profile.setup_actions)
    || firstRequirementLine(profile.required_settings)
    || 'W3C traceparent headers correlate outbound traffic with downstream APM traces.'

  const actions: TelemetryCatalogAction[] = []
  switch (profile.id) {
    case 'opentelemetry':
    case 'datadog':
    case 'newrelic': {
      if (ctx.canManageSystem) {
        actions.push({
          kind: 'link',
          label: 'Controller settings',
          ariaLabel: `Controller settings for ${profile.name}`,
          href: settingsHref('platform', ctx.currentHash),
        })
        actions.push({
          kind: 'link',
          label: 'OTLP trace guide',
          ariaLabel: `OTLP trace guide for ${profile.name}`,
          href: telemetryDocHref('telemetry', ctx.currentHash),
        })
      } else {
        actions.push({
          kind: 'link',
          label: 'Monitoring integrations guide',
          ariaLabel: `Monitoring integrations guide for ${profile.name}`,
          href: telemetryDocHref('dynatrace', ctx.currentHash),
        })
      }
      break
    }
    case 'dynatrace': {
      if (ctx.canManageSystem) {
        actions.push({
          kind: 'link',
          label: 'Notification routes',
          ariaLabel: `Notification routes for ${profile.name}`,
          href: settingsHref('notifications', ctx.currentHash),
        })
      }
      if (isAdmin) {
        actions.push({
          kind: 'link',
          label: 'Dynatrace capture',
          ariaLabel: `Dynatrace capture settings for ${profile.name}`,
          href: settingsHref('dynatrace-capture', ctx.currentHash),
        })
      } else {
        actions.push({
          kind: 'jump-card',
          label: 'View connections',
          ariaLabel: `View connections for ${profile.name}`,
          cardId: 'dynatrace-connections',
        })
      }
      if (!ctx.canManageSystem) {
        actions.push({
          kind: 'link',
          label: 'Dynatrace guide',
          ariaLabel: `Dynatrace guide for ${profile.name}`,
          href: telemetryDocHref('dynatrace-monitoring', ctx.currentHash),
        })
      }
      break
    }
    case 'elastic': {
      if (isAdmin) {
        actions.push({
          kind: 'link',
          label: 'Elastic capture',
          ariaLabel: `Elastic capture settings for ${profile.name}`,
          href: settingsHref('elk-capture', ctx.currentHash),
        })
      }
      if (ctx.canManageProjects && ctx.runMonitorSourcesEnabled) {
        actions.push({
          kind: 'launch-source',
          label: 'Add monitor source',
          ariaLabel: `Add monitor source for ${profile.name}`,
          pack: 'elastic',
        })
      } else {
        actions.push({
          kind: 'jump-card',
          label: 'View connections',
          ariaLabel: `View connections for ${profile.name}`,
          cardId: 'elk-connections',
        })
      }
      if (!isAdmin) {
        actions.push({
          kind: 'link',
          label: 'Elastic guide',
          ariaLabel: `Elastic guide for ${profile.name}`,
          href: telemetryDocHref('elastic-monitoring', ctx.currentHash),
        })
      }
      break
    }
    default: {
      actions.push({
        kind: 'link',
        label: ctx.canManageSystem ? 'Controller settings' : 'Monitoring integrations guide',
        ariaLabel: `${ctx.canManageSystem ? 'Controller settings' : 'Monitoring integrations guide'} for ${profile.name}`,
        href: ctx.canManageSystem
          ? settingsHref('platform', ctx.currentHash)
          : telemetryDocHref('dynatrace', ctx.currentHash),
      })
      break
    }
  }

  return {
    id: profile.id,
    name: profile.name,
    subtitle: APM_SUBTITLES[profile.id] || 'Outbound APM correlation & delivery adapter',
    badge: apmProfileStatusBadge(profile.status),
    signals,
    requirementText,
    actions,
  }
}

export function buildMonitorPackRowModel(
  pack: InfrastructureMonitorPack,
  ctx: TelemetryCatalogContext,
): MonitorPackRowModel {
  const isAdmin = ctx.canManageSystem || ctx.canManageProjects
  const canLaunchSource = Boolean(ctx.projectId && ctx.canManageProjects && ctx.runMonitorSourcesEnabled)
  const canRegisterCollector = Boolean(ctx.projectId && ctx.canManageSystem)
  const matchKeys = normalizedMatchesForPack(pack.id, ctx.enabledMessagingPacks)

  const activeSourceCount = (ctx.configuredSourcePacks ?? []).filter(item => matchKeys.has(item)).length
  const allowedCollectorCount = (ctx.allowedCollectorPacks ?? []).filter(item => matchKeys.has(item)).length

  const subtitle = PACK_SUBTITLES[pack.id]
    || [pack.source ? formatTelemetrySignalLabel(pack.source) : '', pack.resource_type ? formatTelemetrySignalLabel(pack.resource_type) : '']
      .filter(Boolean)
      .join(' · ')
    || 'Infrastructure metric pack'

  const prerequisiteText =
    firstRequirementLine(pack.setup_actions)
    || PACK_DEFAULT_PREREQUISITES[pack.id]
    || 'Configure a collector or Prometheus monitor source to ingest samples into runs.'

  const actions: TelemetryCatalogAction[] = []

  switch (pack.id) {
    case 'cloudwatch': {
      if (canLaunchSource) {
        actions.push({
          kind: 'launch-source',
          label: 'Add monitor source',
          ariaLabel: `Add monitor source for ${pack.name}`,
          pack: 'cloudwatch',
        })
      }
      if (canRegisterCollector) {
        actions.push({
          kind: 'register-collector',
          label: 'Register Collector',
          ariaLabel: `Register Collector for ${pack.name}`,
          pack: 'cloudwatch',
        })
      }
      actions.push(
        ctx.canManageSystem
          ? {
              kind: 'link',
              label: 'Cloud targets',
              ariaLabel: `Cloud targets for ${pack.name}`,
              href: settingsHref('cloud', ctx.currentHash),
            }
          : {
              kind: 'link',
              label: 'Native analytics guide',
              ariaLabel: `Native analytics guide for ${pack.name}`,
              href: telemetryDocHref('native-analytics', ctx.currentHash),
            },
      )
      break
    }
    case 'azure-monitor': {
      if (canLaunchSource) {
        actions.push({
          kind: 'launch-source',
          label: 'Add monitor source',
          ariaLabel: `Add monitor source for ${pack.name}`,
          pack: 'azure-monitor',
        })
      }
      if (canRegisterCollector) {
        actions.push({
          kind: 'register-collector',
          label: 'Register Collector',
          ariaLabel: `Register Collector for ${pack.name}`,
          pack: 'azure-monitor',
        })
      }
      actions.push(
        isAdmin
          ? {
              kind: 'link',
              label: 'Prometheus test monitoring',
              ariaLabel: `Prometheus test monitoring for ${pack.name}`,
              href: settingsHref('prometheus-capture', ctx.currentHash),
            }
          : {
              kind: 'link',
              label: 'Native analytics guide',
              ariaLabel: `Native analytics guide for ${pack.name}`,
              href: telemetryDocHref('native-analytics', ctx.currentHash),
            },
      )
      break
    }
    case 'kubernetes': {
      actions.push({
        kind: 'switch-category',
        label: 'Open Fleet',
        ariaLabel: `Open Fleet for ${pack.name}`,
        categoryId: 'fleet',
      })
      if (ctx.canManageSystem) {
        actions.push({
          kind: 'link',
          label: 'Connect cluster',
          ariaLabel: `Connect cluster for ${pack.name}`,
          href: settingsHref('clusters', ctx.currentHash),
        })
      }
      break
    }
    case 'linux-hosts': {
      if (canLaunchSource) {
        actions.push({
          kind: 'launch-source',
          label: 'Add monitor source',
          ariaLabel: `Add monitor source for ${pack.name}`,
          pack: 'linux-hosts',
        })
      }
      if (canRegisterCollector) {
        actions.push({
          kind: 'register-collector',
          label: 'Register Collector',
          ariaLabel: `Register Collector for ${pack.name}`,
          pack: 'linux-hosts',
        })
      }
      if (!canLaunchSource && !canRegisterCollector) {
        actions.push({
          kind: 'jump-card',
          label: 'View collectors',
          ariaLabel: `View collectors for ${pack.name}`,
          cardId: 'collectors',
        })
        actions.push({
          kind: 'link',
          label: 'Monitoring guide',
          ariaLabel: `Monitoring guide for ${pack.name}`,
          href: telemetryDocHref('monitoring-governance', ctx.currentHash),
        })
      }
      break
    }
    case 'jvm': {
      if (canLaunchSource) {
        actions.push({
          kind: 'launch-source',
          label: 'Add JMX source',
          ariaLabel: `Add JMX source for ${pack.name}`,
          pack: 'jmx',
        })
      }
      if (canRegisterCollector) {
        actions.push({
          kind: 'register-collector',
          label: 'Register Collector',
          ariaLabel: `Register Collector for ${pack.name}`,
          pack: 'jvm',
        })
      }
      actions.push(
        isAdmin
          ? {
              kind: 'link',
              label: 'Prometheus test monitoring',
              ariaLabel: `Prometheus test monitoring for ${pack.name}`,
              href: settingsHref('prometheus-capture', ctx.currentHash),
            }
          : {
              kind: 'link',
              label: 'Prometheus guide',
              ariaLabel: `Prometheus guide for ${pack.name}`,
              href: telemetryDocHref('prometheus-monitoring', ctx.currentHash),
            },
      )
      break
    }
    case 'database': {
      if (canLaunchSource) {
        actions.push({
          kind: 'launch-source',
          label: 'Add JDBC source',
          ariaLabel: `Add JDBC source for ${pack.name}`,
          pack: 'jdbc',
        })
      } else if (canRegisterCollector) {
        actions.push({
          kind: 'register-collector',
          label: 'Register Collector',
          ariaLabel: `Register Collector for ${pack.name}`,
          pack: 'database',
        })
      }
      actions.push(
        isAdmin
          ? {
              kind: 'link',
              label: 'Prometheus test monitoring',
              ariaLabel: `Prometheus test monitoring for ${pack.name}`,
              href: settingsHref('prometheus-capture', ctx.currentHash),
            }
          : {
              kind: 'link',
              label: 'Prometheus guide',
              ariaLabel: `Prometheus guide for ${pack.name}`,
              href: telemetryDocHref('prometheus-monitoring', ctx.currentHash),
            },
      )
      break
    }
    case 'web-server': {
      if (canLaunchSource) {
        actions.push({
          kind: 'launch-source',
          label: 'Add monitor source',
          ariaLabel: `Add monitor source for ${pack.name}`,
          pack: 'prometheus',
        })
      }
      actions.push({
        kind: 'link',
        label: 'Open Script Builder',
        ariaLabel: `Open Script Builder for ${pack.name}`,
        href: preserveWorkspaceScopeHref('#/tests?view=scripts', ctx.currentHash ?? ''),
      })
      if (isAdmin) {
        actions.push({
          kind: 'link',
          label: 'Prometheus test monitoring',
          ariaLabel: `Prometheus test monitoring for ${pack.name}`,
          href: settingsHref('prometheus-capture', ctx.currentHash),
        })
      }
      break
    }
    case 'queue-brokers': {
      const preferredMessagingPack = ctx.enabledMessagingPacks?.[0] || 'prometheus'
      if (canLaunchSource) {
        actions.push({
          kind: 'launch-source',
          label: 'Add monitor source',
          ariaLabel: `Add monitor source for ${pack.name}`,
          pack: preferredMessagingPack,
        })
      }
      if (isAdmin) {
        actions.push({
          kind: 'link',
          label: 'Prometheus test monitoring',
          ariaLabel: `Prometheus test monitoring for ${pack.name}`,
          href: settingsHref('prometheus-capture', ctx.currentHash),
        })
      }
      actions.push({
        kind: 'link',
        label: 'Messaging guide',
        ariaLabel: `Messaging guide for ${pack.name}`,
        href: telemetryDocHref('messaging', ctx.currentHash),
      })
      break
    }
    case 'gpu-inference': {
      if (canLaunchSource) {
        actions.push({
          kind: 'launch-source',
          label: 'Add Prometheus source',
          ariaLabel: `Add Prometheus source for ${pack.name}`,
          pack: 'prometheus-query',
        })
      }
      actions.push(
        isAdmin
          ? {
              kind: 'link',
              label: 'Prometheus test monitoring',
              ariaLabel: `Prometheus test monitoring for ${pack.name}`,
              href: settingsHref('prometheus-capture', ctx.currentHash),
            }
          : {
              kind: 'link',
              label: 'Prometheus guide',
              ariaLabel: `Prometheus guide for ${pack.name}`,
              href: telemetryDocHref('prometheus-monitoring', ctx.currentHash),
            },
      )
      break
    }
    default: {
      if (canLaunchSource && MONITOR_SOURCE_PACK_SET.has(pack.id)) {
        actions.push({
          kind: 'launch-source',
          label: 'Add monitor source',
          ariaLabel: `Add monitor source for ${pack.name}`,
          pack: pack.id,
        })
      }
      if (canRegisterCollector) {
        actions.push({
          kind: 'register-collector',
          label: 'Register Collector',
          ariaLabel: `Register Collector for ${pack.name}`,
          pack: pack.id,
        })
      }
      if (actions.length === 0) {
        actions.push({
          kind: 'link',
          label: 'Monitoring integrations guide',
          ariaLabel: `Monitoring integrations guide for ${pack.name}`,
          href: telemetryDocHref('dynatrace', ctx.currentHash),
        })
      }
      break
    }
  }

  return {
    id: pack.id,
    name: pack.name,
    subtitle,
    badge: monitorPackTierBadge(pack.status),
    signals: summarizeSignals(pack.signals),
    prerequisiteText,
    activeSourceCount,
    allowedCollectorCount,
    actions,
  }
}
