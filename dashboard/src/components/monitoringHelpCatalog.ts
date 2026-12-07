import type { SelectedSettingTarget } from './settingsHelpCatalog'

export const MONITOR_CATEGORIES = [
  // The Parquet analysis workspace sits on Overview, shown only where it is enabled
  // (a separate Analysis tab duplicated Overview for every other project).
  { id: 'overview', label: 'Overview', cardIds: ['production-readiness', 'threshold-alerts', 'system-health', 'parquet-analysis'] },
  // Cloud connections and execution targets are the normalized path; the
  // cluster registry remains available unchanged for Kubernetes deployments.
  { id: 'fleet', label: 'Fleet', cardIds: ['capacity', 'generators', 'fleet-alerts', 'fleet-audit'] },
  { id: 'telemetry', label: 'Telemetry', cardIds: ['run-monitor-sources', 'telemetry-diagnostics', 'apm-integrations', 'monitor-packs', 'collectors', 'elk-connections', 'dynatrace-connections', 'prometheus-test-connections'] },
  { id: 'alerts', label: 'Alerts', cardIds: ['production-readiness', 'threshold-alerts', 'fleet-alerts', 'telemetry-diagnostics'] },
  { id: 'schedules', label: 'Schedules', cardIds: ['run-calendar'] },
] as const

export type MonitoringCategoryKey = typeof MONITOR_CATEGORIES[number]['id']

export interface MonitoringRelatedSetting {
  id: string
  label: string
}

export interface MonitoringCategoryHelp {
  id: MonitoringCategoryKey
  title: string
  scope: string
  pollingText: string
  accessText: string
  summary: string
  implications: string
  docsHref?: string
  relatedSettings: MonitoringRelatedSetting[]
}

export interface MonitoringCardHelp {
  key: string
  cardId: string
  categoryId: MonitoringCategoryKey
  title: string
  scope: string
  summary: string
  whatItMonitors: string
  operationalNote: string
  relatedSettings: MonitoringRelatedSetting[]
}

export const MONITORING_CATEGORY_HELP: Record<MonitoringCategoryKey, MonitoringCategoryHelp> = {
  overview: {
    id: 'overview',
    title: 'Overview',
    scope: 'Controller-wide + active project',
    pollingText: 'Auto-refreshes every 5s while tab is visible; manual Refresh available',
    accessText: 'Visible to signed-in operators; restart and policy links require system admin',
    summary: 'Summarizes control-plane availability, infrastructure readiness checks, runtime service endpoints, and shared SLA incident history.',
    implications: 'Infrastructure checks (Kubernetes API, metadata database, cache backend, and generator RPC) reflect controller-wide health, while SLA incident history is scoped to the active project.',
    docsHref: '#/docs?guide=admin-guide&article=platform',
    relatedSettings: [
      { id: 'platform', label: 'Controller settings' },
      { id: 'thresholds', label: 'Alert & stop policies' },
      { id: 'authentication', label: 'Authentication' },
    ],
  },
  fleet: {
    id: 'fleet',
    title: 'Fleet',
    scope: 'Cluster / Pool / Generator',
    pollingText: 'Polls generator inventory, fleet alerts, capacity, and audit every 5s when visible',
    accessText: 'Fleet audit and pod restarts require system admin; capacity is project-scoped',
    summary: 'Tracks distributed load generator pods, effective VUser slot availability, placement alerts, and generator provisioning metadata.',
    implications: 'Pods sharing an explicit APEXLOAD_GENERATOR_ID across StatefulSet replicas are disambiguated by target address. When running in local mode, runs execute inside the controller without distributed generators.',
    docsHref: '#/docs?guide=admin-guide&article=platform',
    relatedSettings: [
      { id: 'cloud', label: 'Connections & targets' },
      { id: 'clusters', label: 'Connect cluster' },
      { id: 'pools', label: 'Configure pools' },
      { id: 'capacity', label: 'Capacity source' },
    ],
  },
  telemetry: {
    id: 'telemetry',
    title: 'Telemetry',
    scope: 'Project + controller observers',
    pollingText: 'Polls APM profiles and monitor packs on sweep; child cards refresh on demand',
    accessText: 'Project admins manage capture sources; collectors require system admin',
    summary: 'Coordinates run-bound metric sources, outbound APM trace correlation, monitoring collectors, and external observability connections.',
    implications: 'APM profiles describe outbound W3C traceparent delivery, while Elastic, Dynatrace, and Prometheus test-monitoring cards ingest external evidence into opted-in runs.',
    relatedSettings: [
      { id: 'prometheus', label: 'APEX platform graphs' },
      { id: 'elk-capture', label: 'Elastic capture settings' },
      { id: 'dynatrace-capture', label: 'Dynatrace capture settings' },
      { id: 'prometheus-capture', label: 'Prometheus test monitoring settings' },
    ],
  },
  alerts: {
    id: 'alerts',
    title: 'Alerts',
    scope: 'Deployment advisories + project SLA',
    pollingText: 'Polls fleet alerts, system readiness, and service inventory every 5s',
    accessText: 'Alert acknowledgements and policy links require system admin',
    summary: 'Consolidates active deployment advisories, readiness degradation, fleet placement warnings, SLA incident history, and telemetry sample drops.',
    implications: 'Acknowledging a fleet alert or SLA incident records operator acknowledgment without suppressing future threshold evaluations.',
    relatedSettings: [
      { id: 'thresholds', label: 'Alert & stop policies' },
      { id: 'notifications', label: 'Notification routes' },
    ],
  },
  schedules: {
    id: 'schedules',
    title: 'Schedules',
    scope: 'Project calendar + scheduler engine',
    pollingText: 'Polls schedule health and calendar events across the selected date window every 5s',
    accessText: 'Scheduler health requires observer access; approvals and pool edits require system admin',
    summary: 'Displays scheduled cron runs, execution plans, active tests, and approved capacity timeslots across week, day, and month horizons.',
    implications: 'Select any calendar event to inspect its owner, workload VUsers, duration, and generator host topology in the Details tab or calendar panel.',
    relatedSettings: [
      { id: 'scheduling', label: 'Schedule defaults' },
      { id: 'allocations', label: 'Standing allocations' },
    ],
  },
}

export const MONITORING_CARD_HELP: Record<string, MonitoringCardHelp> = {
  'system-health': {
    key: 'system-health',
    cardId: 'system-health',
    categoryId: 'overview',
    title: 'Control Plane',
    scope: 'Controller-wide',
    summary: 'Shows controller REST API responsiveness, WebSocket stream health, execution mode, instance address, and build versions.',
    whatItMonitors: 'Monitors /api/v1/health, active WebSocket subscriber connections, controller/UI build provenance, and distributed generator count.',
    operationalNote: 'Restarting the controller rolls the configured Deployment and terminates any in-flight tests if not force-confirmed safely.',
    relatedSettings: [
      { id: 'platform', label: 'Controller settings' },
      { id: 'authentication', label: 'Authentication' },
    ],
  },
  'threshold-alerts': {
    key: 'threshold-alerts',
    cardId: 'threshold-alerts',
    categoryId: 'overview',
    title: 'Recent SLA Threshold Alerts',
    scope: 'Active project',
    summary: 'Streams shared SLA incident evaluations, filterable by search query, acknowledgment state, severity, and time window.',
    whatItMonitors: 'Persisted SLA breach evaluations across test runs in the active project, including stop-requested escalations.',
    operationalNote: 'Policy thresholds and automated stop actions are configured globally under Alert & stop policies. Metric SLAs never appear here: they are judged when a run ends and shown in its run report.',
    relatedSettings: [{ id: 'thresholds', label: 'Alert & stop policies' }, { id: 'metric-slas', label: 'Metric SLAs' }],
  },
  'production-readiness': {
    key: 'production-readiness',
    cardId: 'production-readiness',
    categoryId: 'overview',
    title: 'Readiness & Services',
    scope: 'Controller-wide infrastructure',
    summary: 'Evaluates platform dependency checks (Kubernetes API, metadata store, cache backend, generator RPC, auth mode) alongside registered backend and frontend services.',
    whatItMonitors: 'Live readiness probes and discovered backend controller/generator/recorder endpoints plus active dashboard origin.',
    operationalNote: 'Multiple generator pods sharing the same generator_id are disambiguated by target address so each replica remains individually visible.',
    relatedSettings: [
      { id: 'platform', label: 'Controller settings' },
      { id: 'clusters', label: 'Connect cluster' },
    ],
  },
  'parquet-analysis': {
    key: 'parquet-analysis',
    cardId: 'parquet-analysis',
    categoryId: 'overview',
    title: 'Native analysis engine',
    scope: 'Active project',
    summary: 'Provides SQL/Parquet native result inspection when native analysis capabilities are enabled for the active project.',
    whatItMonitors: 'Availability of native Parquet analytics and query execution against archived project run artifacts.',
    operationalNote: 'Remains compact when disabled or unavailable so standard monitoring cards stay unobstructed.',
    relatedSettings: [{ id: 'analysis', label: 'Project analysis' }],
  },
  capacity: {
    key: 'capacity',
    cardId: 'capacity',
    categoryId: 'fleet',
    title: 'Capacity',
    scope: 'Cluster / Pool / Project',
    summary: 'Calculates effective available VUser capacity, eligible generators, active slots, reserved window slots, and project allocations.',
    whatItMonitors: 'Real-time capacity inventory across connected generators, accounting for cordoned/unhealthy exclusions and reserved timeslots.',
    operationalNote: 'Project usage is shown for active and pending slots on the selected project without treating normal load as a fleet warning.',
    relatedSettings: [
      { id: 'capacity', label: 'Capacity source' },
      { id: 'allocations', label: 'Standing allocations' },
    ],
  },
  generators: {
    key: 'generators',
    cardId: 'generators',
    categoryId: 'fleet',
    title: 'Generators',
    scope: 'Generator fleet',
    summary: 'Aggregates connected generator pods, issue counts, aggregate VUser headroom, and fallback configured cloud clusters/pools.',
    whatItMonitors: 'Per-pod connection status, CPU/memory usage vs limits, goroutine counts, and Peak capacity meters inside Generator Inventory.',
    operationalNote: 'Open View details to inspect individual pods or trigger a targeted pod restart when Kubernetes restart capabilities are enabled.',
    relatedSettings: [
      { id: 'pools', label: 'Configure pools' },
      { id: 'clusters', label: 'Connect cluster' },
      { id: 'cloud', label: 'Connections & targets' },
    ],
  },
  'fleet-alerts': {
    key: 'fleet-alerts',
    cardId: 'fleet-alerts',
    categoryId: 'fleet',
    title: 'Fleet Alerts',
    scope: 'Cluster / Generator',
    summary: 'Lists placement blockers and health advisories such as unreachable generators, drained/cordoned nodes, saturated capacity, and missing protocol runtimes.',
    whatItMonitors: 'Generator-derived placement conditions and alert acknowledgment state.',
    operationalNote: 'Filter or search large alert feeds here, or inspect them alongside readiness degradation under the Alerts tab.',
    relatedSettings: [{ id: 'pools', label: 'Configure pools' }],
  },
  'fleet-audit': {
    key: 'fleet-audit',
    cardId: 'fleet-audit',
    categoryId: 'fleet',
    title: 'Fleet Audit',
    scope: 'Deployment-wide governance',
    summary: 'Displays recent fleet, generator, pool, and provisioning audit events for platform administrators.',
    whatItMonitors: 'Filtered governance trail covering generator drain state changes, pool modifications, and async provisioning requests.',
    operationalNote: 'Only visible to system administrators; full filter and export controls open Governance audit.',
    relatedSettings: [{ id: 'audit', label: 'Governance audit' }],
  },
  'run-monitor-sources': {
    key: 'run-monitor-sources',
    cardId: 'run-monitor-sources',
    categoryId: 'telemetry',
    title: 'Run monitor sources',
    scope: 'Active project',
    summary: 'Manages reusable monitoring source definitions that tests bind into runs, including collector-based packs and direct provider queries.',
    whatItMonitors: 'Configured monitoring packs (linux-hosts, prometheus, jmx, otel-metrics, cloudwatch, etc.) and collector agent bindings.',
    operationalNote: 'Requires project run-monitoring enablement (APEXLOAD_RUN_MONITOR_PROJECTS) and a registered collector for push-based infrastructure packs.',
    relatedSettings: [{ id: 'prometheus-capture', label: 'Prometheus test monitoring settings' }],
  },
  'telemetry-diagnostics': {
    key: 'telemetry-diagnostics',
    cardId: 'telemetry-diagnostics',
    categoryId: 'telemetry',
    title: 'Telemetry Diagnostics',
    scope: 'Running / recent tests',
    summary: 'Surfaces real-time telemetry pipeline anomalies such as dropped samples, exporter backpressure, or target scrape errors.',
    whatItMonitors: 'Live WebSocket diagnostic frames grouped by worst severity across sampled tests.',
    operationalNote: 'Select View details to open the complete sample log and error breakdown modal.',
    relatedSettings: [{ id: 'prometheus', label: 'APEX platform graphs' }],
  },
  'apm-integrations': {
    key: 'apm-integrations',
    cardId: 'apm-integrations',
    categoryId: 'telemetry',
    title: 'APM Profiles',
    scope: 'Controller-wide',
    summary: 'Lists outbound trace correlation and event delivery profiles (W3C traceparent, OpenTelemetry, Dynatrace webhooks).',
    whatItMonitors: 'Configured vs available outbound APM adapters and any unavailable enabled exporter.',
    operationalNote: 'Outbound APM propagation injects tracecontext headers into load traffic; inbound run evidence uses the test-monitoring connection cards below.',
    relatedSettings: [{ id: 'notifications', label: 'Notification routes' }],
  },
  'monitor-packs': {
    key: 'monitor-packs',
    cardId: 'monitor-packs',
    categoryId: 'telemetry',
    title: 'Monitor Packs',
    scope: 'Controller catalog',
    summary: 'Shows available infrastructure monitor packs classified by Native support, Integration contract, and Preview availability.',
    whatItMonitors: 'Supported metric pack catalog, expected signal families, and prerequisite setup instructions.',
    operationalNote: 'Preview packs (such as AWS CloudWatch and Azure Monitor) count separately from contracts so totals stay exact.',
    relatedSettings: [{ id: 'dashboards', label: 'Import dashboards' }],
  },
  collectors: {
    key: 'collectors',
    cardId: 'collectors',
    categoryId: 'telemetry',
    title: 'Monitoring Collectors',
    scope: 'Active project',
    summary: 'Registers, rotates credentials for, and inspects heartbeat freshness of external apexload-collector-agent instances.',
    whatItMonitors: 'Collector agent liveness, allowed metric packs, last heartbeat timestamp, and submitted metric snapshots.',
    operationalNote: 'Registration and token rotation issue a one-time bearer token; copy it before closing the token modal. On the monitored host, configure apexload-collector-agent with APEXLOAD_CONTROLLER_URL, APEXLOAD_COLLECTOR_ID, APEXLOAD_COLLECTOR_TOKEN, and APEXLOAD_COLLECTOR_PACKS (15s default heartbeat).',
    relatedSettings: [{ id: 'platform', label: 'Controller settings' }],
  },
  'elk-connections': {
    key: 'elk-connections',
    cardId: 'elk-connections',
    categoryId: 'telemetry',
    title: 'Elastic (ELK) Connections',
    scope: 'Active project',
    summary: 'Summarizes configured Elasticsearch and OpenSearch test-capture connections and their verification revision state.',
    whatItMonitors: 'Saved index patterns, endpoint health, and direct vs collector execution mode for Elastic run capture.',
    operationalNote: 'Project admins can open full editing, index discovery, and secret bindings in Elastic capture settings.',
    relatedSettings: [{ id: 'elk-capture', label: 'Elastic capture settings' }],
  },
  'dynatrace-connections': {
    key: 'dynatrace-connections',
    cardId: 'dynatrace-connections',
    categoryId: 'telemetry',
    title: 'Dynatrace SaaS Connections',
    scope: 'Active project',
    summary: 'Summarizes Classic Environment API and Platform Grail API capture connections for project runs.',
    whatItMonitors: 'Configured metrics, problems, logs, events, trace spans, and entity topology capabilities.',
    operationalNote: 'Manage full discovery selectors, scan byte budgets, and secret references under Dynatrace capture settings.',
    relatedSettings: [{ id: 'dynatrace-capture', label: 'Dynatrace capture settings' }],
  },
  'prometheus-test-connections': {
    key: 'prometheus-test-connections',
    cardId: 'prometheus-test-connections',
    categoryId: 'telemetry',
    title: 'Prometheus test monitoring',
    scope: 'Active project',
    summary: 'Summarizes target-system Prometheus HTTP API and Azure Monitor managed Prometheus connections for run metric ingestion.',
    whatItMonitors: 'Saved PromQL endpoint revision, verification state, and execution location (controller or assigned collector).',
    operationalNote: 'Distinct from APEX platform graphs (controller metrics), this card configures target SUT Prometheus sources for runs.',
    relatedSettings: [{ id: 'prometheus-capture', label: 'Prometheus test monitoring settings' }],
  },
  'target-evidence': {
    key: 'target-evidence',
    cardId: 'target-evidence',
    categoryId: 'telemetry',
    title: 'Platform Prometheus Evidence',
    scope: 'Controller-wide',
    summary: 'Queries controller-configured Prometheus graphs for platform health metrics over the last 15 minutes, 1 hour, or 24 hours.',
    whatItMonitors: 'Series exported by APEX controller and generator scrape targets when Prometheus graphs are enabled and access is permitted.',
    operationalNote: 'Use Configure datasource to set or verify the controller-wide Prometheus endpoint.',
    relatedSettings: [{ id: 'prometheus', label: 'APEX platform graphs' }],
  },
  'run-calendar': {
    key: 'run-calendar',
    cardId: 'run-calendar',
    categoryId: 'schedules',
    title: 'Run Calendar & Reservations',
    scope: 'Active project + scheduler',
    summary: 'Unified schedule grid combining cron projections, execution plans, live/completed runs, and capacity timeslot reservations.',
    whatItMonitors: 'Run windows, day-scale continuation spans, capacity bookings, and underlying scheduler sweep health.',
    operationalNote: 'Click any calendar event to view host shards and controller topology in Details; check Configured -> Schedules & reservations for scheduler sweep counters.',
    relatedSettings: [
      { id: 'scheduling', label: 'Schedule defaults' },
      { id: 'allocations', label: 'Standing allocations' },
    ],
  },
  'monitoring.refresh': {
    key: 'monitoring.refresh',
    cardId: 'monitoring.refresh',
    categoryId: 'overview',
    title: 'Manual Refresh',
    scope: 'Active monitoring category',
    summary: 'Coalesces an immediate refresh for whichever monitoring category is currently active, updating card values and clearing resolved stale flags.',
    whatItMonitors: 'Re-fetches all endpoints owned by the active category immediately instead of waiting for the 5-second background interval.',
    operationalNote: 'Coalesced with background polls via per-generation queueing so rapid clicks or project switches never race.',
    relatedSettings: [{ id: 'platform', label: 'Controller settings' }],
  },
  'monitoring.timeslots': {
    key: 'monitoring.timeslots',
    cardId: 'run-calendar',
    categoryId: 'schedules',
    title: 'Capacity Reservations (Timeslots)',
    scope: 'Active project',
    summary: 'Reserves dedicated generator or fleet pool capacity over a future time window and manages pending approval workflows.',
    whatItMonitors: 'Booked reservation intervals, approval status (pending / approved / rejected), bound test IDs, and pool conflicts.',
    operationalNote: 'If approving a booking encounters a scheduling overlap conflict, enter an explicit override reason to record approval safely.',
    relatedSettings: [
      { id: 'scheduling', label: 'Schedule defaults' },
      { id: 'allocations', label: 'Standing allocations' },
      { id: 'pools', label: 'Configure pools' },
    ],
  },
  'monitoring.advisories': {
    key: 'monitoring.advisories',
    cardId: 'monitoring.advisories',
    categoryId: 'alerts',
    title: 'System Advisories Summary',
    scope: 'Deployment-wide',
    summary: 'Aggregates worst-case severity entries across readiness, services, control plane, fleet, telemetry, and scheduler sweeps.',
    whatItMonitors: 'Every monitoring subsystem returning warning, danger, or incomplete/unknown telemetry.',
    operationalNote: 'Use Inspect buttons to jump directly to the owning monitoring category.',
    relatedSettings: [
      { id: 'thresholds', label: 'Alert & stop policies' },
      { id: 'notifications', label: 'Notification routes' },
    ],
  },
}

export function getMonitorCategoryHelp(categoryId: MonitoringCategoryKey): MonitoringCategoryHelp {
  return MONITORING_CATEGORY_HELP[categoryId] ?? MONITORING_CATEGORY_HELP.overview
}

export function getMonitorCardHelp(key: string): MonitoringCardHelp | undefined {
  return MONITORING_CARD_HELP[key]
}

export function resolveMonitoringFieldFromEventTarget(target: EventTarget | null): SelectedSettingTarget | null {
  if (!(target instanceof Element)) return null

  // Interactive controls stay undisturbed unless explicitly tagged with data-monitor-help
  // or data-setting-field; container-level help wrappers must not swallow row actions/links.
  const actionEl = target.closest('button, a[href], [role="tab"]')
  if (actionEl && !actionEl.hasAttribute('data-monitor-help') && !actionEl.hasAttribute('data-setting-field')) {
    return null
  }

  const explicitHelp = target.closest<HTMLElement>('[data-monitor-help]')
  if (explicitHelp?.dataset.monitorHelp && MONITORING_CARD_HELP[explicitHelp.dataset.monitorHelp]) {
    return { key: explicitHelp.dataset.monitorHelp }
  }

  const annotatedField = target.closest<HTMLElement>('[data-setting-field]')
  if (annotatedField?.dataset.settingField && MONITORING_CARD_HELP[annotatedField.dataset.settingField]) {
    const rowAttr = annotatedField.dataset.settingRowIndex
    const rowIndex = rowAttr !== undefined && /^\d+$/.test(rowAttr) ? Number(rowAttr) : undefined
    return { key: annotatedField.dataset.settingField, rowIndex }
  }

  if (actionEl) return null

  const focusableMonitorTarget = target.closest<HTMLElement>('input, select, textarea, summary, [role="region"][tabindex="0"]')
  if (!focusableMonitorTarget) return null

  const owningCard = focusableMonitorTarget.closest<HTMLElement>('[data-card-id]')
  if (owningCard?.dataset.cardId && MONITORING_CARD_HELP[owningCard.dataset.cardId]) {
    return { key: owningCard.dataset.cardId }
  }

  return null
}
