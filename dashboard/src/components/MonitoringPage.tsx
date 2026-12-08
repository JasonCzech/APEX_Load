import MonitoringEvidenceCard from './MonitoringEvidenceCard'
import AnalysisWorkspace from './AnalysisWorkspace'
import { ApiError, request } from '../hooks/apiClient'
import { formatDateTime } from '../utils/dateTime'
import { RunMonitorSources } from './RunMonitoring'
import { buildAPMProfileRowModel, buildMonitorPackRowModel, type TelemetryCatalogAction } from './telemetryCatalogModel'
import ThresholdIncidentPanel from './ThresholdIncidentPanel'
import type { IncidentHealth } from './thresholdIncidentModel'
import { readCalendarPreferences, saveCalendarPreferences, requestMonitoringTabFocus } from './monitoringWorkspaceModel'
import './MonitoringWorkspace.css'
import TabList from './ux/TabList'
import PodCapacityMeter from './PodCapacityMeter'
import PanelToggle from './ux/PanelToggle'
import DialogLayer from './ux/DialogLayer'
import ReturnBanner from './ux/ReturnBanner'
import { AuditEventTable } from './AuditEventTable'
import { handleTabKey } from './tabKeyboard'
import { settingsHref } from './settingsNavigation'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { useState, useEffect, useLayoutEffect, useCallback, useMemo, useRef, type ReactNode } from 'react'
import { formatDatetimeLocalValue } from './newTestScheduleFormat'
import { type WebSocketConnectionState } from '../hooks/useWebSocket'
import { useApi } from '../hooks/useApi'
import { useClustersApi } from '../hooks/api/useClustersApi'
import { useFleetApi } from '../hooks/api/useFleetApi'
import type { ClusterConnection } from '../types/cluster'
import type { FleetPool } from '../types/fleet'
import { useProject } from '../hooks/useProject'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { useModalDialog } from '../hooks/useModalDialog'
import { useHasTopbarContributionProvider, useTopbarContribution, type TopbarMetaTone } from '../hooks/TopbarContributionProvider'
import { APMIntegrationProfilesResponse, DashboardAuditEvent, FleetAlert, FleetCapacityResponse, HealthResponse, InfrastructureMonitorPacksResponse, ProvisionerInfo, RunCalendarCapacityDay, RunCalendarEvent, RunCalendarResponse, ScenarioScheduleHealth, SystemInventoryGenerator, SystemInventoryResponse, SystemReadinessResponse, SystemRestartCapabilities, SystemRestartRequest, SystemServicesResponse, TelemetryDiagnosticEntry } from '../types'
import { readStoredString, readStoredStringArray, writeStoredJSON, writeStoredString } from '../utils/browserStorage'
import { formatTelemetryDiagnosticTime, telemetryDiagnosticSeverityClass } from './monitoringTelemetryDiagnostics'
import { type ThresholdAlertEntry } from '../thresholdAlerts'
import ConfirmDestructiveModal, { type DestructiveConfirmation } from './ConfirmDestructiveModal'
import MonitoringCollectorsCard from './MonitoringCollectorsCard'
import ELKConnectionsCard from './ELKConnectionsCard'
import DynatraceConnectionsCard from './DynatraceConnectionsCard'
import PrometheusConnectionsCard from './PrometheusConnectionsCard'
import TimeslotsPanel from './TimeslotsPanel'
import MonitoringRightRail, { MONITORING_RIGHT_RAIL_COLLAPSED_KEY } from './MonitoringRightRail'
import { evaluateScheduleHealth, type ChildPanelSummaries, type MonitoringConfiguredEntry, type MonitoringConfiguredSummaryInput } from './monitoringConfiguredSummaryModel'
import { MONITOR_CATEGORIES, resolveMonitoringFieldFromEventTarget } from './monitoringHelpCatalog'
import { type SelectedSettingTarget } from './settingsHelpCatalog'
import { useSettingFieldSelection } from './useSettingFieldSelection'
import { dialogBackdropProps } from './dialogBackdropProps'
import { frontendBuildMetadata, type FrontendBuildComponentInfo } from '../buildMetadata'
import { fleetCapacitySummary } from '../utils/fleetCapacitySummary'
import './CreateTestModal.css'
import './StatusBadge.css'

interface Props {
  connectionState: WebSocketConnectionState
  telemetryDiagnostics?: TelemetryDiagnosticEntry[]
  thresholdAlerts?: ThresholdAlertEntry[]
  onAcknowledgeThresholdAlert?: (key: string) => void
  onSelectTest?: (id: string) => void
  canManageSystem?: boolean
  canManageProjects?: boolean
  canManageTests?: boolean
  // globalObservers says whether the session may read the controller-wide
  // observers (schedule health, platform graphs): 'loading' until effective
  // access answers. Only those it may read are requested.
  globalObservers?: 'allowed' | 'denied' | 'loading'
  initialCategoryId?: MonitorCategoryId
  activeCategoryId?: MonitorCategoryId
  onCategoryChange?: (categoryId: MonitorCategoryId) => void
  onScheduleForDate?: (prefillStartLocal: string) => void
  returnTo?: string
  currentHash?: string
  fleetEventSignal?: number
}

const EMPTY_GENERATORS: SystemInventoryResponse['generators'] = []
const EMPTY_SERVICES: SystemServicesResponse['services'] = []
const EMPTY_FLEET_ALERTS: FleetAlert[] = []

export type MonitorCategoryId = typeof MONITOR_CATEGORIES[number]['id']

const MONITOR_CATEGORY_SUBTITLES: Record<MonitorCategoryId, string> = {
  overview: 'Control plane health, infrastructure readiness, and SLA incident history',
  fleet: 'Distributed generator capacity, pod health, and placement alerts',
  telemetry: 'Run-bound monitor sources, collectors, and observability connections',
  alerts: 'Deployment advisories, SLA breaches, and telemetry degradation',
  schedules: 'Scheduled run calendar, capacity reservations, and scheduler health',
}

function sameStringList(left?: readonly string[], right?: readonly string[]): boolean {
  const a = left ?? []
  const b = right ?? []
  return a.length === b.length && a.every((item, index) => item === b[index])
}

function monitoringFallbackHash(locationHash: string, categoryId: MonitorCategoryId): string {
  const basePath = categoryId === 'fleet' ? '#/fleet' : categoryId === 'schedules' ? '#/schedules' : '#/monitoring'
  const params = new URLSearchParams()
  if (basePath === '#/monitoring' && categoryId !== 'overview') {
    params.set('category', categoryId)
  }
  const rawQuery = locationHash.includes('?') ? locationHash.split('?')[1] : ''
  if (rawQuery) {
    const currentParams = new URLSearchParams(rawQuery)
    for (const key of ['projectId', 'applicationId', 'releaseId']) {
      const value = currentParams.get(key)
      if (value) params.set(key, value)
    }
  }
  const query = params.toString()
  return query ? `${basePath}?${query}` : basePath
}
type RunCalendarView = 'month' | 'week' | 'day'
type RunCalendarFilter = 'all' | 'cron' | 'ad_hoc' | 'execution_plan' | 'current'
type MonitorSeverity = 'healthy' | 'unknown' | 'warning' | 'danger'
type RefreshWork = () => Promise<void>
type CardFreshnessResult = { cardId: string; ok: boolean }
type ReadinessFetchState = 'loading' | 'loaded' | 'stale' | 'error'





type RestartAction = {
  targetType: SystemRestartRequest['target_type']
  scope: SystemRestartRequest['scope']
  target: string
  title: string
  description: string
  targetLabel: string
  confirmLabel: string
  warning?: string
  forceDescription?: string
}

function formatReadinessStatus(status?: string): string {
  switch (status) {
    case 'ready':
      return 'Ready'
    case 'degraded':
      return 'Degraded'
    case 'not_ready':
      return 'Not ready'
    default:
      return status || 'checking'
  }
}

function formatReadinessCheckName(name: string): string {
  const labels: Record<string, string> = {
    kubernetes_api: 'Kubernetes API',
    metadata_store: 'Metadata Store',
    cache_backend: 'Cache Backend',
    archive_writer: 'Archive Writer',
    generator_rpc: 'Generator RPC',
    telemetry_fanout: 'Telemetry Fan-out',
    auth_mode: 'Auth Mode',
    scheduler_state: 'Scheduler State',
  }
  if (labels[name]) return labels[name]
  return name
    .split('_')
    .filter(Boolean)
    .map(part => part.charAt(0).toUpperCase() + part.slice(1))
    .join(' ')
}

type InfrastructureReadinessState = 'ready' | 'degraded' | 'not_ready' | 'not_configured' | 'not_reported' | 'checking' | 'unknown'

const REQUIRED_INFRASTRUCTURE_READINESS_CHECKS = ['kubernetes_api', 'metadata_store', 'cache_backend'] as const
const INFRASTRUCTURE_READINESS_CHECK_NAMES = new Set<string>(REQUIRED_INFRASTRUCTURE_READINESS_CHECKS)

function readinessDetailString(check: SystemReadinessResponse['checks'][number] | undefined, key: string): string {
  const value = check?.details?.[key]
  return typeof value === 'string' ? value.trim() : ''
}

function readinessDetailNumber(check: SystemReadinessResponse['checks'][number] | undefined, key: string): number | null {
  const value = check?.details?.[key]
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

function infrastructureReadinessState(check: SystemReadinessResponse['checks'][number] | undefined, fetchState: ReadinessFetchState): InfrastructureReadinessState {
  if (!check) {
    if (fetchState === 'loading') return 'checking'
    if (fetchState === 'error') return 'unknown'
    return 'not_reported'
  }
  if (check.name === 'kubernetes_api' && check.status === 'ready' && check.details?.enabled === false) return 'not_configured'
  if (check.status === 'not_configured' || check.status === 'not_reported' || check.status === 'checking') return check.status
  if (check.status === 'ready' || check.status === 'degraded' || check.status === 'not_ready') return check.status
  return 'unknown'
}

function infrastructureReadinessLabel(kind: 'kubernetes' | 'metadata' | 'cache', check: SystemReadinessResponse['checks'][number] | undefined): string {
  if (kind === 'kubernetes') return 'Kubernetes API'
  if (kind === 'metadata') {
    switch (readinessDetailString(check, 'store_type').toLowerCase()) {
      case 'postgres':
      case 'postgresql':
        return 'PostgreSQL Metadata Store'
      case 'sqlite':
        return 'SQLite Metadata Store'
      default:
        return 'Metadata Store'
    }
  }
  switch (readinessDetailString(check, 'cache_backend').toLowerCase()) {
    case 'redis':
      return 'Redis Cache'
    case 'valkey':
      return 'Valkey Cache'
    case 'memory':
      return 'In-memory Cache'
    default:
      return 'Cache Backend'
  }
}

function infrastructureReadinessStatusLabel(state: InfrastructureReadinessState): string {
  switch (state) {
    case 'ready': return 'Ready'
    case 'degraded': return 'Degraded'
    case 'not_ready': return 'Not ready'
    case 'not_configured': return 'Not applicable'
    case 'not_reported': return 'Not reported'
    case 'checking': return 'Checking'
    default: return 'Unknown'
  }
}

function infrastructureReadinessStatusClass(state: InfrastructureReadinessState): string {
  return `monitor-infrastructure-status-${state.replace('_', '-')}`
}

function infrastructureStateMonitorSeverity(state: InfrastructureReadinessState): MonitorSeverity {
  switch (state) {
    case 'not_ready':
      return 'danger'
    case 'degraded':
      return 'warning'
    case 'ready':
    case 'not_configured':
      return 'healthy'
    default:
      return 'unknown'
  }
}

function infrastructureReadinessSummary(
  state: InfrastructureReadinessState,
  check: SystemReadinessResponse['checks'][number] | undefined,
): string {
  switch (state) {
    case 'checking':
      return 'Waiting for readiness data.'
    case 'unknown':
      return check?.message || 'The readiness endpoint is unavailable.'
    case 'not_reported':
      return 'Not reported by this controller.'
    case 'not_configured':
      return 'This runtime does not use this optional integration.'
    default:
      return check?.message || infrastructureReadinessStatusLabel(state)
  }
}

function monitorSeverityRank(severity: MonitorSeverity): number {
  switch (severity) {
    case 'danger':
      return 3
    case 'warning':
      return 2
    case 'unknown':
      return 1
    default:
      return 0
  }
}

function worstMonitorSeverity(...severities: MonitorSeverity[]): MonitorSeverity {
  return severities.reduce((worst, severity) => (
    monitorSeverityRank(severity) > monitorSeverityRank(worst) ? severity : worst
  ), 'healthy' as MonitorSeverity)
}

function statusMonitorSeverity(status?: string): MonitorSeverity {
  const normalized = (status || '').trim().toLowerCase()
  if (!normalized || normalized === 'unknown' || normalized === 'checking') return 'unknown'
  if (['healthy', 'ok', 'ready', 'running', 'active', 'connected'].includes(normalized)) return 'healthy'
  if (['failed', 'unhealthy', 'unreachable', 'unavailable', 'not_ready', 'error'].includes(normalized)) return 'danger'
  if (['degraded', 'stopping', 'draining', 'cordoned', 'paused'].includes(normalized)) return 'warning'
  return 'warning'
}

function websocketMonitorSeverity(connectionState: WebSocketConnectionState): MonitorSeverity {
  if (connectionState === 'connected') return 'healthy'
  if (connectionState === 'disconnected') return 'danger'
  return 'warning'
}

function groupedMonitorHeaderLabel(severity: MonitorSeverity): string {
  switch (severity) {
    case 'danger':
      return 'attention'
    case 'warning':
      return 'degraded'
    case 'unknown':
      return 'checking'
    default:
      return 'healthy'
  }
}

type ApiCallResult<T> =
  | { ok: true; value: T }
  | { ok: false; forbidden?: boolean }

async function settleApiCall<T>(request: () => Promise<T>): Promise<ApiCallResult<T>> {
  try {
    return { ok: true, value: await request() }
  } catch (err) {
    return { ok: false, forbidden: err instanceof ApiError && err.status === 403 }
  }
}

function formatBuildVersion(version?: string, displayVersion?: string): string {
  const raw = (displayVersion || version || '').trim()
  if (!raw) return '-'
  if (/^[0-9a-fA-F]{12,64}$/.test(raw)) return `dev+${raw.slice(0, 7)}`
  if (raw.length > 1 && /^[vV][0-9]/.test(raw)) return raw
  return /^[0-9]/.test(raw) ? `v${raw}` : raw
}

function formatBuildDate(buildTime?: string): string {
  const raw = (buildTime || '').trim()
  if (!raw) return '-'
  const parsed = new Date(raw)
  if (Number.isNaN(parsed.getTime())) return raw
  return parsed.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
}

function fullBuildTimeTitle(buildTime?: string): string | undefined {
  const raw = (buildTime || '').trim()
  if (!raw) return undefined
  const parsed = new Date(raw)
  return Number.isNaN(parsed.getTime()) ? raw : formatDateTime(parsed, { seconds: true })
}

function displayControllerInstanceName(id?: string): string {
  const value = (id || '').trim()
  if (!value) return '-'
  // Generated controller IDs use hostname/unique-id so HA instances remain
  // distinct. The hostname is the useful operator-facing name.
  const [name] = value.split('/', 1)
  return name || value
}

function displayControllerAddress(address?: string): string {
  const value = (address || '').trim()
  if (!value) return '-'
  if (/^(0\.0\.0\.0|\[::\]|::)?(:\d+)?$/.test(value) && window.location.host) {
    return window.location.host
  }
  return value
}

interface ComponentBuildRow {
  id: string
  name: string
  version: string
  buildDate: string
  buildTime?: string
}

function frontendBuildRow(id: string, name: string, info: FrontendBuildComponentInfo): ComponentBuildRow {
  return {
    id,
    name,
    version: formatBuildVersion(info.version),
    buildDate: formatBuildDate(info.buildTime),
    buildTime: fullBuildTimeTitle(info.buildTime),
  }
}

function controllerBuildRow(health: HealthResponse | null): ComponentBuildRow {
  return {
    id: 'controller',
    name: 'Controller',
    version: formatBuildVersion(health?.version, health?.display_version),
    buildDate: formatBuildDate(health?.build_time),
    buildTime: fullBuildTimeTitle(health?.build_time),
  }
}

const STATIC_FRONTEND_BUILD_ROWS = [
  frontendBuildRow('vite-server', 'Vite Server', frontendBuildMetadata.viteServer),
  frontendBuildRow('ux', 'UX', frontendBuildMetadata.ux),
]

function restartErrorMessage(error: unknown): string {
  if (typeof error === 'object' && error !== null) {
    const payload = (error as { payload?: unknown }).payload
    if (typeof payload === 'object' && payload !== null) {
      const message = (payload as { message?: unknown; error?: unknown }).message || (payload as { error?: unknown }).error
      if (typeof message === 'string' && message.trim()) return message
    }
    const message = (error as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) return message
  }
  return 'Restart request failed.'
}

const FLEET_ALERT_PAGE = 25
const CATEGORY_SWITCH_STALE_MS = 2000

export default function MonitoringPage({ connectionState, telemetryDiagnostics = [], onSelectTest, canManageSystem = false, canManageProjects = false, canManageTests = false, globalObservers = 'allowed', initialCategoryId = 'overview', activeCategoryId: controlledCategoryId, onCategoryChange, onScheduleForDate, returnTo, currentHash: currentHashProp, fleetEventSignal = 0 }: Props) {
  const api = useApi()
  const { listClusters } = useClustersApi()
  const { listFleetPools } = useFleetApi()
  // Saved clusters and pools, shown on Fleet until they report generators, so
  // a configuration made in Settings is visible where the fleet is watched.
  const [fleetConfiguration, setFleetConfiguration] = useState<{ clusters: ClusterConnection[]; pools: FleetPool[] } | null>(null)
  const { runGuarded } = useNavigationGuardRunner()
  const { activeProject } = useProject()
  const activeProjectId = activeProject?.id
  const refreshGenerationRef = useRef(0)
  const refreshScopeRef = useRef(activeProjectId)
  const initializedScopeRef = useRef<string | null>(null)
  const initialRefreshCompleteRef = useRef(false)
  const calendarRefreshRangeRef = useRef('')
  const refreshInFlightRef = useRef<Promise<void> | null>(null)
  const readinessRefreshInFlightRef = useRef<Promise<boolean> | null>(null)
  const queuedRefreshRef = useRef<{ generation: number; works: Map<string, RefreshWork> } | null>(null)
  const categoryRefreshedAtRef = useRef<Partial<Record<MonitorCategoryId, number>>>({})
  const fleetEventGenerationRef = useRef(0)
  const renderedProjectScopeRef = useRef(activeProjectId)
  const renderedCategoryRef = useRef<MonitorCategoryId>(controlledCategoryId ?? initialCategoryId)
  refreshScopeRef.current = activeProjectId
  const [health, setHealth] = useState<HealthResponse | null>(null)
  const [scheduleHealth, setScheduleHealth] = useState<ScenarioScheduleHealth | null>(null)
  // A role the scheduler's health is not shown to is not asked for it; one
  // refused anyway (an older controller without the operation) is not asked
  // again, since each refresh would only repeat the refusal.
  const [scheduleHealthRefused, setScheduleHealthRefused] = useState(false)
  const scheduleHealthForbidden = globalObservers === 'denied' || scheduleHealthRefused
  const scheduleHealthSkipped = scheduleHealthForbidden || globalObservers === 'loading'
  const [runCalendar, setRunCalendar] = useState<RunCalendarResponse | null>(null)
  const [calendarView, setCalendarView] = useState<RunCalendarView>(() => readCalendarPreferences(activeProjectId).view)
  const [calendarAnchor, setCalendarAnchor] = useState<Date>(() => readCalendarPreferences(activeProjectId).anchor)
  const [calendarFilter, setCalendarFilter] = useState<RunCalendarFilter>(() => readCalendarPreferences(activeProjectId).filter)
  const [showQueuedRuns, setShowQueuedRuns] = useState(() => readCalendarPreferences(activeProjectId).showQueued)
  useEffect(() => {
    saveCalendarPreferences(activeProjectId, { view: calendarView, anchor: calendarAnchor, filter: calendarFilter, showQueued: showQueuedRuns })
  }, [activeProjectId, calendarView, calendarAnchor, calendarFilter, showQueuedRuns])
  const [selectedCalendarEventId, setSelectedCalendarEventId] = useState<string | null>(null)
  const [inventory, setInventory] = useState<SystemInventoryResponse | null>(null)
  const [systemReadiness, setSystemReadiness] = useState<SystemReadinessResponse | null>(null)
  const [readinessFetchState, setReadinessFetchState] = useState<ReadinessFetchState>('loading')
  const [systemServices, setSystemServices] = useState<SystemServicesResponse | null>(null)
  const [apmProfiles, setApmProfiles] = useState<APMIntegrationProfilesResponse | null>(null)
  const [monitorPacks, setMonitorPacks] = useState<InfrastructureMonitorPacksResponse | null>(null)
  // null means "never fetched successfully" so an unavailable fleet alert feed is
  // never reported as "clear"; an empty array means "fetched, no alerts".
  const [fleetAlerts, setFleetAlerts] = useState<FleetAlert[] | null>(null)
  const [fleetAlertActionError, setFleetAlertActionError] = useState<string | null>(null)
  const [fleetAlertActionBusy, setFleetAlertActionBusy] = useState<string | null>(null)
  const [fleetAuditEvents, setFleetAuditEvents] = useState<DashboardAuditEvent[]>([])
  const [fleetCapacity, setFleetCapacity] = useState<FleetCapacityResponse | null>(null)
  const [provisioner, setProvisioner] = useState<ProvisionerInfo | null>(null)
  const [restartCapabilities, setRestartCapabilities] = useState<SystemRestartCapabilities | null>(null)
  const [restartAction, setRestartAction] = useState<RestartAction | null>(null)
  const [restartError, setRestartError] = useState<string | null>(null)
  const [restartMessage, setRestartMessage] = useState<string | null>(null)
  const [restartLoading, setRestartLoading] = useState(false)
  const [isTelemetryModalOpen, setIsTelemetryModalOpen] = useState(false)
  const [isGeneratorsModalOpen, setIsGeneratorsModalOpen] = useState(false)
  const [internalCategoryId, setInternalCategoryId] = useState<MonitorCategoryId>(initialCategoryId)
  const activeCategoryId = controlledCategoryId ?? internalCategoryId
  const [locationHash, setLocationHash] = useState(() => (typeof window === 'undefined' ? '' : window.location.hash))
  useEffect(() => {
    if (typeof window === 'undefined') return undefined
    const syncHash = () => setLocationHash(window.location.hash)
    window.addEventListener('hashchange', syncHash)
    window.addEventListener('popstate', syncHash)
    return () => {
      window.removeEventListener('hashchange', syncHash)
      window.removeEventListener('popstate', syncHash)
    }
  }, [])
  const currentHash = currentHashProp && currentHashProp.length > 0
    ? currentHashProp
    : monitoringFallbackHash(locationHash, activeCategoryId)
  const [nativeAnalysisAvailable, setNativeAnalysisAvailable] = useState(false)
  useEffect(() => {
    setNativeAnalysisAvailable(false)
    if (!activeProjectId) return undefined
    const controller = new AbortController()
    request<{ enabled?: boolean; native_parquet?: boolean }>(`/analysis/capabilities?project_id=${encodeURIComponent(activeProjectId)}`, { signal: controller.signal })
      .then(caps => { if (!controller.signal.aborted) setNativeAnalysisAvailable(Boolean(caps?.enabled && caps?.native_parquet)) })
      .catch(() => undefined)
    return () => controller.abort()
  }, [activeProjectId])
  const [cardOrder, setCardOrder] = useState<string[]>(() => readStoredStringArray('apexload.monitoring.cardOrder'))
  const [lastRefreshed, setLastRefreshed] = useState<Date | null>(null)
  const [manualRefreshing, setManualRefreshing] = useState(false)
  const [staleCardIds, setStaleCardIds] = useState<string[]>([])
  const [readinessLiveAnnouncement, setReadinessLiveAnnouncement] = useState('')
  const readinessLiveAnnouncementRef = useRef('')
  const telemetryDialogRef = useRef<HTMLDivElement>(null)
  const generatorsDialogRef = useRef<HTMLDivElement>(null)
  const [rightRailCollapsed, setRightRailCollapsed] = useState(() => readStoredString(MONITORING_RIGHT_RAIL_COLLAPSED_KEY) === 'true')
  const [selectedHelpTarget, setSelectedHelpTarget] = useState<SelectedSettingTarget | null>(null)
  const [helpFocusTrigger, setHelpFocusTrigger] = useState(0)
  const [detailsFocusTrigger, setDetailsFocusTrigger] = useState(0)
  const [highlightedCardId, setHighlightedCardId] = useState<string | null>(null)
  const highlightTimerRef = useRef<number | null>(null)
  const pendingJumpCardRef = useRef<{ cardId: string; categoryId: MonitorCategoryId } | null>(null)
  const [childSummaries, setChildSummaries] = useState<ChildPanelSummaries>({})
  const [sourcePackBindings, setSourcePackBindings] = useState<{ configuredPacks: string[]; enabledMessagingPacks: string[] }>({
    configuredPacks: [],
    enabledMessagingPacks: [],
  })
  const [collectorAllowedPacks, setCollectorAllowedPacks] = useState<string[]>([])
  const [requestedMonitorSourcePack, setRequestedMonitorSourcePack] = useState<{ pack: string; nonce: number } | null>(null)
  const [requestedCollectorPack, setRequestedCollectorPack] = useState<{ pack: string; nonce: number } | null>(null)
  const [monitorPackTierFilter, setMonitorPackTierFilter] = useState<'all' | 'supported' | 'integration_contract' | 'preview'>('all')
  const launcherNonceRef = useRef(0)

  useEffect(() => {
    setRequestedMonitorSourcePack(null)
    setRequestedCollectorPack(null)
    setSourcePackBindings({ configuredPacks: [], enabledMessagingPacks: [] })
    setCollectorAllowedPacks([])
  }, [activeProjectId])

  useEffect(() => () => {
    if (highlightTimerRef.current !== null) window.clearTimeout(highlightTimerRef.current)
  }, [])

  const toggleRightRailCollapsed = useCallback(() => {
    setRightRailCollapsed(prev => {
      const next = !prev
      writeStoredString(MONITORING_RIGHT_RAIL_COLLAPSED_KEY, next ? 'true' : 'false')
      return next
    })
  }, [])

  const handleSelectHelpTarget = useCallback((resolved: SelectedSettingTarget) => {
    setSelectedHelpTarget(prev => (
      prev?.key === resolved.key && prev?.rowIndex === resolved.rowIndex ? prev : resolved
    ))
  }, [])

  const openCardHelp = useCallback((cardKey: string) => {
    setSelectedHelpTarget({ key: cardKey })
    setRightRailCollapsed(false)
    writeStoredString(MONITORING_RIGHT_RAIL_COLLAPSED_KEY, 'false')
    setHelpFocusTrigger(count => count + 1)
  }, [])

  const { callbackRef: monitoringMainCallbackRef, elementRef: monitoringMainRef } = useSettingFieldSelection(
    handleSelectHelpTarget,
    '',
    resolveMonitoringFieldFromEventTarget,
  )

  const jumpToCardElement = useCallback((cardId: string) => {
    const target = monitoringMainRef.current?.querySelector<HTMLElement>(`[data-card-id="${cardId}"]`)
    if (target) {
      target.scrollIntoView?.({ behavior: 'smooth', block: 'nearest' })
    }
    setHighlightedCardId(cardId)
    if (highlightTimerRef.current !== null) window.clearTimeout(highlightTimerRef.current)
    highlightTimerRef.current = window.setTimeout(() => {
      setHighlightedCardId(current => (current === cardId ? null : current))
      highlightTimerRef.current = null
    }, 1800)
  }, [monitoringMainRef])

  const selectCategory = useCallback((id: MonitorCategoryId, options?: { onProceed?: () => void; focusTab?: boolean }) => {
    runGuarded(() => {
      options?.onProceed?.()
      if ((options?.focusTab ?? true) && onCategoryChange && id !== activeCategoryId) requestMonitoringTabFocus(id)
      if (controlledCategoryId === undefined) {
        setInternalCategoryId(id)
      }
      onCategoryChange?.(id)
    })
  }, [activeCategoryId, controlledCategoryId, onCategoryChange, runGuarded])

  const launchMonitorSourcePack = useCallback((pack: string) => {
    const nonce = ++launcherNonceRef.current
    setRequestedMonitorSourcePack({ pack, nonce })
    jumpToCardElement('run-monitor-sources')
  }, [jumpToCardElement])

  const launchCollectorRegistration = useCallback((pack: string) => {
    const nonce = ++launcherNonceRef.current
    setRequestedCollectorPack({ pack, nonce })
    jumpToCardElement('collectors')
  }, [jumpToCardElement])

  const renderTelemetryCatalogAction = useCallback((action: TelemetryCatalogAction, keyPrefix: string) => {
    if (action.kind === 'link') {
      return (
        <a key={`${keyPrefix}:${action.label}`} className="related-link" aria-label={action.ariaLabel} href={action.href}>
          {action.label}
        </a>
      )
    }
    if (action.kind === 'launch-source') {
      return (
        <button
          key={`${keyPrefix}:${action.label}`}
          type="button"
          className="btn btn-secondary btn-sm"
          aria-label={action.ariaLabel}
          onClick={() => launchMonitorSourcePack(action.pack)}
        >
          {action.label}
        </button>
      )
    }
    if (action.kind === 'register-collector') {
      return (
        <button
          key={`${keyPrefix}:${action.label}`}
          type="button"
          className="btn btn-secondary btn-sm"
          aria-label={action.ariaLabel}
          onClick={() => launchCollectorRegistration(action.pack)}
        >
          {action.label}
        </button>
      )
    }
    if (action.kind === 'jump-card') {
      return (
        <button
          key={`${keyPrefix}:${action.label}`}
          type="button"
          className="btn btn-secondary btn-sm"
          aria-label={action.ariaLabel}
          onClick={() => jumpToCardElement(action.cardId)}
        >
          {action.label}
        </button>
      )
    }
    return (
      <button
        key={`${keyPrefix}:${action.label}`}
        type="button"
        className="btn btn-secondary btn-sm"
        aria-label={action.ariaLabel}
        onClick={() => selectCategory(action.categoryId)}
      >
        {action.label}
      </button>
    )
  }, [jumpToCardElement, launchCollectorRegistration, launchMonitorSourcePack, selectCategory])

  const handleRunMonitorSourcesSummary = useCallback((summary: NonNullable<ChildPanelSummaries['runMonitorSources']>) => {
    setChildSummaries(prev => (
      prev.runMonitorSources?.status === summary.status
      && prev.runMonitorSources?.sourceCount === summary.sourceCount
      && prev.runMonitorSources?.collectorCount === summary.collectorCount
      && prev.runMonitorSources?.error === summary.error
        ? prev
        : { ...prev, runMonitorSources: summary }
    ))
  }, [])

  const handleSourcePackBindingsChange = useCallback((bindings: { configuredPacks: string[]; enabledMessagingPacks: string[] }) => {
    setSourcePackBindings(prev => (
      sameStringList(prev.configuredPacks, bindings.configuredPacks)
      && sameStringList(prev.enabledMessagingPacks, bindings.enabledMessagingPacks)
        ? prev
        : bindings
    ))
  }, [])

  const handleCollectorsSummary = useCallback((summary: NonNullable<ChildPanelSummaries['collectors']>) => {
    setChildSummaries(prev => (
      prev.collectors?.total === summary.total
      && prev.collectors?.online === summary.online
      && prev.collectors?.stale === summary.stale
      && prev.collectors?.offline === summary.offline
      && prev.collectors?.pending === summary.pending
      && prev.collectors?.loading === summary.loading
      && prev.collectors?.error === summary.error
      && prev.collectors?.noProject === summary.noProject
        ? prev
        : { ...prev, collectors: summary }
    ))
  }, [])

  const handleCollectorAllowedPacksChange = useCallback((allowedPacks: string[]) => {
    setCollectorAllowedPacks(prev => (sameStringList(prev, allowedPacks) ? prev : allowedPacks))
  }, [])

  const handleELKSummary = useCallback((summary: NonNullable<ChildPanelSummaries['elkConnections']>) => {
    setChildSummaries(prev => (
      prev.elkConnections?.total === summary.total
      && prev.elkConnections?.enabled === summary.enabled
      && prev.elkConnections?.loading === summary.loading
      && prev.elkConnections?.error === summary.error
      && prev.elkConnections?.restricted === summary.restricted
      && prev.elkConnections?.noProject === summary.noProject
        ? prev
        : { ...prev, elkConnections: summary }
    ))
  }, [])

  const handleDynatraceSummary = useCallback((summary: NonNullable<ChildPanelSummaries['dynatraceConnections']>) => {
    setChildSummaries(prev => (
      prev.dynatraceConnections?.total === summary.total
      && prev.dynatraceConnections?.enabled === summary.enabled
      && prev.dynatraceConnections?.loading === summary.loading
      && prev.dynatraceConnections?.error === summary.error
      && prev.dynatraceConnections?.noProject === summary.noProject
        ? prev
        : { ...prev, dynatraceConnections: summary }
    ))
  }, [])

  const handlePrometheusSummary = useCallback((summary: NonNullable<ChildPanelSummaries['prometheusConnections']>) => {
    setChildSummaries(prev => (
      prev.prometheusConnections?.total === summary.total
      && prev.prometheusConnections?.enabled === summary.enabled
      && prev.prometheusConnections?.loading === summary.loading
      && prev.prometheusConnections?.error === summary.error
      && prev.prometheusConnections?.noProject === summary.noProject
        ? prev
        : { ...prev, prometheusConnections: summary }
    ))
  }, [])

  const handleTimeslotsSummary = useCallback((summary: NonNullable<ChildPanelSummaries['timeslots']>) => {
    setChildSummaries(prev => (
      prev.timeslots?.total === summary.total
      && prev.timeslots?.approved === summary.approved
      && prev.timeslots?.pending === summary.pending
      && prev.timeslots?.loading === summary.loading
      && prev.timeslots?.error === summary.error
      && prev.timeslots?.noProject === summary.noProject
        ? prev
        : { ...prev, timeslots: summary }
    ))
  }, [])

  const handlePlatformEvidenceSummary = useCallback((summary: NonNullable<ChildPanelSummaries['platformEvidence']>) => {
    setChildSummaries(prev => (
      prev.platformEvidence?.loaded === summary.loaded
      && prev.platformEvidence?.seriesCount === summary.seriesCount
      && prev.platformEvidence?.error === summary.error
      && prev.platformEvidence?.access === summary.access
        ? prev
        : { ...prev, platformEvidence: summary }
    ))
  }, [])

  useModalDialog({
    dialogRef: telemetryDialogRef,
    enabled: isTelemetryModalOpen,
    onClose: () => setIsTelemetryModalOpen(false),
  })
  useModalDialog({
    dialogRef: generatorsDialogRef,
    enabled: isGeneratorsModalOpen,
    onClose: () => setIsGeneratorsModalOpen(false),
  })

  const recordCardFreshness = useCallback((results: CardFreshnessResult[]) => {
    setStaleCardIds(current => {
      const next = new Set(current)
      results.forEach(result => {
        if (result.ok) next.delete(result.cardId)
        else next.add(result.cardId)
      })
      return Array.from(next).sort()
    })
  }, [])

  const runCoalescedRefresh = useCallback((queueKey: string, work: RefreshWork): Promise<void> => {
    const enqueuedGeneration = refreshGenerationRef.current
    if (refreshInFlightRef.current) {
      // Keep the latest pending refresh per category within the active generation
      // so queueing another category does not drop an earlier distinct category.
      if (!queuedRefreshRef.current || enqueuedGeneration > queuedRefreshRef.current.generation) {
        queuedRefreshRef.current = { generation: enqueuedGeneration, works: new Map([[queueKey, work]]) }
      } else if (enqueuedGeneration === queuedRefreshRef.current.generation) {
        queuedRefreshRef.current.works.set(queueKey, work)
      }
      return refreshInFlightRef.current
    }

    const request = (async () => {
      let nextItem: { generation: number; work: RefreshWork } | null = { generation: enqueuedGeneration, work }
      while (nextItem) {
        if (nextItem.generation === refreshGenerationRef.current) {
          await nextItem.work()
        }
        const pending = queuedRefreshRef.current
        const firstEntry = pending?.works.entries().next().value as [string, RefreshWork] | undefined
        if (!pending || !firstEntry) {
          queuedRefreshRef.current = null
          nextItem = null
        } else {
          pending.works.delete(firstEntry[0])
          if (pending.works.size === 0) queuedRefreshRef.current = null
          nextItem = { generation: pending.generation, work: firstEntry[1] }
        }
      }
    })().finally(() => {
      if (refreshInFlightRef.current === request) refreshInFlightRef.current = null
    })
    refreshInFlightRef.current = request
    return request
  }, [])

  const [incidentStatus, setIncidentStatus] = useState<IncidentHealth>({ severity: 'unknown', label: 'Checking coverage', summary: 'Waiting for policy and evaluation data.' })

  useLayoutEffect(() => {
    if (renderedProjectScopeRef.current === activeProjectId) return
    renderedProjectScopeRef.current = activeProjectId
    refreshGenerationRef.current += 1
    fleetEventGenerationRef.current += 1
    const savedCalendar = readCalendarPreferences(activeProjectId)
    setCalendarView(savedCalendar.view)
    setCalendarAnchor(savedCalendar.anchor)
    setCalendarFilter(savedCalendar.filter)
    setShowQueuedRuns(savedCalendar.showQueued)
    setScheduleHealth(null)
    setRunCalendar(null)
    setSelectedCalendarEventId(null)
    setFleetAlerts(null)
    setFleetAuditEvents([])
    setFleetCapacity(null)
    setProvisioner(null)
    setIncidentStatus({ severity: 'unknown', label: 'Checking coverage', summary: 'Waiting for policy and evaluation data.' })
    setLastRefreshed(null)
    setStaleCardIds([])
    queuedRefreshRef.current = null
    categoryRefreshedAtRef.current = {}
    setChildSummaries(prev => (prev.platformEvidence ? { platformEvidence: prev.platformEvidence } : {}))
    setSelectedHelpTarget(null)
    setHighlightedCardId(null)
    pendingJumpCardRef.current = null
  }, [activeProjectId])
  const hasTopbarContributionProvider = useHasTopbarContributionProvider()
  const apiHealthSeverity = statusMonitorSeverity(health?.status)
  const websocketSeverity = websocketMonitorSeverity(connectionState)
  const websocketValueClass = connectionState === 'connected' ? 'text-success' : connectionState === 'disconnected' ? 'text-danger' : ''
  const websocketLabel = connectionState === 'connected' ? 'Connected' : connectionState === 'connecting' ? 'Connecting' : 'Disconnected'
  const telemetryWarningCount = telemetryDiagnostics.filter(entry => entry.diagnostic.severity === 'warning').length
  const telemetryDangerCount = telemetryDiagnostics.filter(entry => entry.diagnostic.severity === 'danger').length
  const telemetryLatestEntry = telemetryDiagnostics[0] ?? null
  // The summary shows the worst current condition the header counts, not
  // whichever sample arrived last (newest entries come first).
  const telemetryFocusEntry = telemetryDiagnostics.find(entry => entry.diagnostic.severity === 'danger')
    ?? telemetryDiagnostics.find(entry => entry.diagnostic.severity === 'warning')
    ?? telemetryLatestEntry
  const telemetryFocusLabel = telemetryFocusEntry?.diagnostic.severity === 'danger' ? 'Latest danger' : telemetryFocusEntry?.diagnostic.severity === 'warning' ? 'Latest warning' : 'Latest sample'
  const telemetryHeaderSeverity = telemetryDangerCount > 0 ? 'danger' : telemetryWarningCount > 0 ? 'warning' : telemetryDiagnostics.length ? 'healthy' : 'unknown'
  const telemetryHeaderLabel = telemetryDangerCount > 0
    ? `${telemetryDangerCount} danger`
    : telemetryWarningCount > 0
      ? `${telemetryWarningCount} warning`
      : telemetryDiagnostics.length ? 'No degradation reported' : 'No diagnostic samples'
  const generators = inventory?.generators ?? EMPTY_GENERATORS
  const canRestart = canManageSystem && Boolean(restartCapabilities?.enabled)
  // Kubernetes is in play when a generator runs in a pod or a namespace is configured for restarts.
  const runsOnKubernetes = generators.some(generator => Boolean(generator.pod_name)) || Boolean(restartCapabilities?.namespace)
  const restartDisabledReason = canManageSystem
    ? restartCapabilities?.disabled_reason || (restartCapabilities ? '' : 'Restart capability status is unavailable.')
    : ''
  const generatorConnectedCount = generators.filter(generator => generator.status === 'connected').length
  const generatorIssueCount = generators.length - generatorConnectedCount
  const generatorAvailableCapacity = generators.reduce((sum, generator) => sum + (generator.available_capacity ?? 0), 0)
  const generatorActiveVUsers = generators.reduce((sum, generator) => sum + (generator.active_vusers ?? 0), 0)
  const controllerStatusLabel = inventory?.controller.status || health?.status || 'unknown'
  const controllerHeaderSeverity: MonitorSeverity = statusMonitorSeverity(controllerStatusLabel)
  const controlPlaneHeaderSeverity = worstMonitorSeverity(apiHealthSeverity, websocketSeverity, controllerHeaderSeverity)
  const controlPlaneHeaderLabel = groupedMonitorHeaderLabel(controlPlaneHeaderSeverity)
  const controllerGeneratorInventoryLabel = inventory?.controller.execution_mode === 'distributed'
    ? `${generatorConnectedCount}/${generators.length} connected`
    : inventory?.controller.execution_mode === 'local'
      ? 'Local mode'
      : '-'
  const generatorHeaderSeverity: MonitorSeverity = generatorIssueCount > 0 ? 'warning' : generators.length > 0 ? 'healthy' : 'unknown'
  const generatorHeaderLabel = generators.length > 0
    ? `${generatorConnectedCount}/${generators.length} online`
    : 'no inventory'
  const fleetAlertList = fleetAlerts ?? EMPTY_FLEET_ALERTS
  // Large fleets raise hundreds of alerts: filter them and show a page at a time.
  const [fleetAlertFilter, setFleetAlertFilter] = useState<{ query: string; severity: string; status: string; limit: number }>({ query: '', severity: 'all', status: 'open', limit: FLEET_ALERT_PAGE })
  const filteredFleetAlerts = useMemo(() => fleetAlertList.filter(alert => (
    (fleetAlertFilter.severity === 'all' || alert.severity === fleetAlertFilter.severity)
    && (fleetAlertFilter.status === 'all' || (fleetAlertFilter.status === 'open' ? !alert.acknowledged : alert.acknowledged))
    && (!fleetAlertFilter.query.trim() || `${alert.summary} ${alert.target || ''} ${alert.type || ''}`.toLowerCase().includes(fleetAlertFilter.query.trim().toLowerCase()))
  )), [fleetAlertFilter.query, fleetAlertFilter.severity, fleetAlertFilter.status, fleetAlertList])
  const visibleFleetAlerts = useMemo(() => filteredFleetAlerts.slice(0, fleetAlertFilter.limit), [filteredFleetAlerts, fleetAlertFilter.limit])
  // Not fetched yet, or the latest fetch failed: the feed cannot be summarised as clear.
  const fleetAlertsUnknown = fleetAlerts === null || staleCardIds.includes('fleet-alerts')
  const fleetAlertDangerCount = fleetAlertList.filter(alert => alert.severity === 'danger').length
  const fleetAlertWarningCount = fleetAlertList.filter(alert => alert.severity === 'warning').length
  const fleetAlertHeaderSeverity: MonitorSeverity = fleetAlertDangerCount > 0
    ? 'danger'
    : fleetAlertWarningCount > 0 ? 'warning' : fleetAlertsUnknown ? 'unknown' : generators.length > 0 ? 'healthy' : 'unknown'
  const fleetAlertHeaderLabel = fleetAlertList.length > 0
    ? `${fleetAlertList.length} alert${fleetAlertList.length === 1 ? '' : 's'}`
    : fleetAlertsUnknown ? 'checking' : generators.length > 0 ? 'clear' : 'no inventory'
  const thresholdAlertHeaderSeverity = incidentStatus.severity
  const thresholdAlertHeaderLabel = incidentStatus.label
  const fleetAuditHeaderSeverity: MonitorSeverity = !canManageSystem ? 'unknown' : fleetAuditEvents.length > 0 ? 'healthy' : 'unknown'
  const fleetAuditHeaderLabel = canManageSystem
    ? fleetAuditEvents.length > 0 ? `${fleetAuditEvents.length} event${fleetAuditEvents.length === 1 ? '' : 's'}` : 'quiet'
    : 'admin only'
  const schedulePresentation = evaluateScheduleHealth(scheduleHealth, Date.now(), scheduleHealthForbidden)
  const scheduleHeaderSeverity = schedulePresentation.severity
  const readinessReadyCount = systemReadiness?.checks.filter(check => check.status === 'ready').length ?? 0
  const readinessDegradedCount = systemReadiness?.checks.filter(check => check.status === 'degraded').length ?? 0
  const readinessBlockedCount = systemReadiness?.checks.filter(check => check.status === 'not_ready').length ?? 0
  const readinessChecksByName = useMemo(
    () => new Map((systemReadiness?.checks ?? []).map(check => [check.name, check])),
    [systemReadiness],
  )
  const requiredInfrastructureStates = REQUIRED_INFRASTRUCTURE_READINESS_CHECKS.map(requiredName => (
    infrastructureReadinessState(readinessChecksByName.get(requiredName), readinessFetchState)
  ))
  const missingRequiredInfrastructureCount = REQUIRED_INFRASTRUCTURE_READINESS_CHECKS.filter(
    requiredName => !readinessChecksByName.has(requiredName),
  ).length
  const unknownReportedInfrastructureCount = REQUIRED_INFRASTRUCTURE_READINESS_CHECKS.filter((requiredName, index) => (
    readinessChecksByName.has(requiredName)
    && infrastructureStateMonitorSeverity(requiredInfrastructureStates[index]) === 'unknown'
  )).length
  const readinessDisplayedCheckCount = (systemReadiness?.checks.length ?? 0) + missingRequiredInfrastructureCount
  const hasAllRequiredInfrastructureChecks = systemReadiness !== null && missingRequiredInfrastructureCount === 0
  const allConfiguredReadinessChecksPassing = (systemReadiness?.checks.length ?? 0) > 0
    && systemReadiness?.checks.every(check => check.status === 'ready' || check.status === 'not_configured') === true
  const aggregateReadinessSeverity: MonitorSeverity = systemReadiness?.status === 'not_ready'
    ? 'danger'
    : systemReadiness?.status === 'degraded'
      ? 'warning'
      : systemReadiness?.status === 'ready'
        ? 'healthy'
        : 'unknown'
  const reportedReadinessSeverity = worstMonitorSeverity(
    aggregateReadinessSeverity,
    ...requiredInfrastructureStates.map(infrastructureStateMonitorSeverity),
  )
  const readinessHeaderSeverity = worstMonitorSeverity(
    reportedReadinessSeverity,
    readinessFetchState === 'stale' ? 'warning' : 'healthy',
  )
  const readinessPrimaryLabel = readinessFetchState === 'loading' && !systemReadiness
    ? 'Checking'
    : readinessFetchState === 'error' && !systemReadiness
      ? 'Unavailable'
      : reportedReadinessSeverity === 'danger'
        ? 'Not ready'
        : reportedReadinessSeverity === 'warning'
          ? 'Degraded'
          : readinessFetchState === 'stale'
            ? 'Stale'
            : reportedReadinessSeverity === 'unknown'
              ? 'Unknown'
              : formatReadinessStatus(systemReadiness?.status)
  // Degraded or Not ready names a check the infrastructure list does not show
  // (Auth mode, say), so it is never a bare word beside a list of Ready.
  const readinessProblemNames = (systemReadiness?.checks ?? [])
    .filter(check => !INFRASTRUCTURE_READINESS_CHECK_NAMES.has(check.name))
    .filter(check => check.status === 'degraded' || check.status === 'not_ready')
    .map(check => formatReadinessCheckName(check.name))
  const readinessHeaderQualifiers = systemReadiness ? [
    readinessProblemNames.length > 2 ? `${readinessProblemNames.slice(0, 2).join(', ')} and ${readinessProblemNames.length - 2} more` : readinessProblemNames.join(', '),
    missingRequiredInfrastructureCount > 0 ? `${missingRequiredInfrastructureCount} unreported` : '',
    unknownReportedInfrastructureCount > 0 ? `${unknownReportedInfrastructureCount} unknown` : '',
    readinessFetchState === 'stale' && (reportedReadinessSeverity === 'danger' || reportedReadinessSeverity === 'warning') ? 'stale data' : '',
  ].filter(Boolean) : []
  const readinessHeaderLabel = [readinessPrimaryLabel, ...readinessHeaderQualifiers].join(' · ')
  const readinessFailureChecks = useMemo(() => (
    (systemReadiness?.checks ?? [])
      .filter(check => !INFRASTRUCTURE_READINESS_CHECK_NAMES.has(check.name))
      .filter(check => !['ready', 'not_configured', 'not_reported', 'checking'].includes(check.status))
      .slice(0, 4)
  ), [systemReadiness])
  const apmProfileCount = apmProfiles?.profiles.length ?? 0
  const apmConfiguredCount = apmProfiles?.profiles.filter(profile => profile.status === 'configured').length ?? 0
  const apmUnavailableCount = apmProfiles?.profiles.filter(profile => ['unavailable', 'failed', 'error'].includes(profile.status)).length ?? 0
  const apmHeaderSeverity: MonitorSeverity = apmUnavailableCount > 0 ? 'danger' : 'unknown'
  const apmHeaderLabel = !apmProfiles ? 'checking' : `${apmUnavailableCount > 0 ? `${apmUnavailableCount} unavailable · ` : ''}${apmConfiguredCount} configured · ${apmProfileCount} supported profiles`
  const monitorPackCount = monitorPacks?.packs.length ?? 0
  const monitorPackSupportedCount = monitorPacks?.packs.filter(pack => pack.status === 'supported').length ?? 0
  const monitorPackContractCount = monitorPacks?.packs.filter(pack => pack.status === 'integration_contract').length ?? 0
  const monitorPackPreviewCount = monitorPacks?.packs.filter(pack => pack.status === 'preview').length ?? 0
  const activeMonitorPackTierFilter = monitorPackTierFilter === 'preview' && monitorPackPreviewCount === 0
    ? 'all'
    : monitorPackTierFilter
  const telemetryCatalogContext = useMemo(() => ({
    currentHash,
    projectId: activeProject?.id,
    canManageSystem,
    canManageProjects,
    runMonitorSourcesEnabled: childSummaries.runMonitorSources?.status === 'enabled',
    configuredSourcePacks: sourcePackBindings.configuredPacks,
    allowedCollectorPacks: collectorAllowedPacks,
    enabledMessagingPacks: sourcePackBindings.enabledMessagingPacks,
  }), [
    activeProject?.id,
    canManageProjects,
    canManageSystem,
    childSummaries.runMonitorSources?.status,
    collectorAllowedPacks,
    currentHash,
    sourcePackBindings.configuredPacks,
    sourcePackBindings.enabledMessagingPacks,
  ])
  const filteredMonitorPacks = useMemo(() => (
    (monitorPacks?.packs ?? []).filter(pack => activeMonitorPackTierFilter === 'all' || pack.status === activeMonitorPackTierFilter)
  ), [activeMonitorPackTierFilter, monitorPacks])
  const monitorPackHeaderSeverity: MonitorSeverity = 'unknown'
  const monitorPackHeaderLabel = !monitorPacks ? 'checking' : `${monitorPackSupportedCount}/${monitorPackCount} native`
  const componentBuildRows = useMemo(() => [
    controllerBuildRow(health),
    ...STATIC_FRONTEND_BUILD_ROWS,
  ], [health])
  const dashboardOrigin = getCurrentDashboardOrigin()
  const activeServices = useMemo(() => mergeDashboardService(systemServices?.services ?? EMPTY_SERVICES, dashboardOrigin), [dashboardOrigin, systemServices])
  const backendServices = useMemo(() => activeServices.filter(service => service.kind !== 'frontend'), [activeServices])
  const frontendServices = useMemo(() => activeServices.filter(service => service.kind === 'frontend'), [activeServices])
  const activeServiceCount = activeServices.filter(service => isActiveServiceStatus(service.status)).length
  const serviceIssueCount = activeServices.filter(service => !isActiveServiceStatus(service.status)).length
  const servicesHeaderSeverity: MonitorSeverity = !systemServices && backendServices.length === 0
    ? 'unknown'
    : serviceIssueCount > 0
      ? 'warning'
      : backendServices.length > 0
        ? 'healthy'
        : 'warning'
  const servicesHeaderLabel = !systemServices && backendServices.length === 0
    ? 'checking'
    : backendServices.length === 0
      ? 'frontend only'
      : `${activeServiceCount}/${activeServices.length} active`
  const readinessServicesHeaderSeverity = worstMonitorSeverity(readinessHeaderSeverity, servicesHeaderSeverity)
  const readinessServicesHeaderLabel = readinessServicesHeaderSeverity === servicesHeaderSeverity && servicesHeaderSeverity !== 'healthy'
    ? servicesHeaderLabel
    : readinessServicesHeaderSeverity === readinessHeaderSeverity && readinessHeaderSeverity !== 'healthy'
      ? readinessHeaderLabel
      : groupedMonitorHeaderLabel(readinessServicesHeaderSeverity)
  const readinessLiveSummary = [
    `Readiness ${readinessHeaderLabel}.`,
    ...REQUIRED_INFRASTRUCTURE_READINESS_CHECKS.map((name, index) => (
      `${formatReadinessCheckName(name)} ${infrastructureReadinessStatusLabel(requiredInfrastructureStates[index])}.`
    )),
  ].join(' ')

  useEffect(() => {
    if (readinessLiveAnnouncementRef.current === readinessLiveSummary) return
    readinessLiveAnnouncementRef.current = readinessLiveSummary
    setReadinessLiveAnnouncement(readinessLiveSummary)
  }, [readinessLiveSummary])
  const calendarRange = useMemo(() => getRunCalendarVisibleRange(calendarView, calendarAnchor), [calendarView, calendarAnchor])
  const calendarEvents = useMemo(() => filterRunCalendarEvents(runCalendar?.events ?? [], calendarFilter).filter(event => showQueuedRuns || event.status !== 'queued'), [runCalendar, calendarFilter, showQueuedRuns])
  const calendarModel = useMemo(() => buildRunCalendarModel(calendarView, calendarAnchor, calendarEvents), [calendarView, calendarAnchor, calendarEvents])
  const selectedCalendarEvent = useMemo(
    () => (selectedCalendarEventId ? (runCalendar?.events ?? []).find(event => event.id === selectedCalendarEventId) ?? null : null),
    [runCalendar, selectedCalendarEventId],
  )
  // The badge counts runs; it is not a verdict on them (failed runs show as such in the calendar).
  const calendarHeaderSeverity: MonitorSeverity = !runCalendar ? 'unknown' : runCalendar.truncated ? 'warning' : 'healthy'
  const calendarHeaderLabel = !runCalendar
    ? 'checking'
    : runCalendar.truncated
      ? `${calendarEvents.length.toLocaleString()} shown`
      : `${calendarEvents.length.toLocaleString()} run${calendarEvents.length === 1 ? '' : 's'}`

  const refreshReadiness = useCallback((): Promise<boolean> => {
    if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return Promise.resolve(false)
    if (readinessRefreshInFlightRef.current) return readinessRefreshInFlightRef.current

    const generation = refreshGenerationRef.current
    const projectScope = activeProjectId
    const request = (async () => {
      const result = await settleApiCall(() => api.getSystemReadiness())
      if (generation !== refreshGenerationRef.current || projectScope !== refreshScopeRef.current) return false
      if (result.ok) {
        setSystemReadiness(result.value)
        setReadinessFetchState('loaded')
        return true
      }
      // Preserve a previously loaded response as stale data. If no response
      // has ever loaded, stop presenting the settled failure as "Checking".
      setReadinessFetchState(current => current === 'loaded' || current === 'stale' ? 'stale' : 'error')
      return false
    })().finally(() => {
      if (readinessRefreshInFlightRef.current === request) readinessRefreshInFlightRef.current = null
    })
    readinessRefreshInFlightRef.current = request
    return request
  }, [activeProjectId, api])

  // Overview polls system health. Fleet needs it only for the configured
  // capacity fallback, so it loads health just when no response is held yet
  // (for example when Fleet is opened directly) instead of polling it twice.
  const healthLoadedRef = useRef(false)
  const loadHealth = useCallback(async () => {
    const response = await api.getHealth()
    healthLoadedRef.current = true
    return response
  }, [api])

  const refresh = useCallback((categoryId: MonitorCategoryId = activeCategoryId) => runCoalescedRefresh(categoryId, async () => {
    if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return
    const generation = refreshGenerationRef.current
    const projectScope = activeProjectId
    const isCurrent = () => generation === refreshGenerationRef.current && projectScope === refreshScopeRef.current

    if (categoryId === 'overview') {
      const [healthRes, inventoryRes, restartCapsRes, readinessOk, servicesRes] = await Promise.all([
        settleApiCall(loadHealth),
        settleApiCall(() => api.getSystemInventory()),
        canManageSystem ? settleApiCall(() => api.getRestartCapabilities()) : Promise.resolve({ ok: false } as const),
        refreshReadiness(),
        settleApiCall(() => api.getSystemServices()),
      ])
      if (!isCurrent()) return
      if (healthRes.ok) setHealth(healthRes.value)
      if (inventoryRes.ok) setInventory(inventoryRes.value)
      if (restartCapsRes.ok) setRestartCapabilities(restartCapsRes.value)
      if (servicesRes.ok) setSystemServices(servicesRes.value)
      recordCardFreshness([
        { cardId: 'system-health', ok: healthRes.ok && inventoryRes.ok && (!canManageSystem || restartCapsRes.ok) },
        { cardId: 'production-readiness', ok: readinessOk && servicesRes.ok },
      ])
      categoryRefreshedAtRef.current.overview = Date.now()
      if ([healthRes, inventoryRes, restartCapsRes, servicesRes].some(result => result.ok) || readinessOk) setLastRefreshed(new Date())
      return
    }

    if (categoryId === 'fleet') {
      const [inventoryRes, restartCapsRes, fleetAlertsRes, fleetAuditRes, fleetCapacityRes, provisionerRes, healthRes] = await Promise.all([
        settleApiCall(() => api.getSystemInventory()),
        canManageSystem ? settleApiCall(() => api.getRestartCapabilities()) : Promise.resolve({ ok: false } as const),
        settleApiCall(() => api.getFleetAlerts()),
        canManageSystem ? settleApiCall(() => api.listAuthAuditEvents({ limit: 8, category: 'fleet' })) : Promise.resolve({ ok: false } as const),
        settleApiCall(() => api.getFleetCapacity(projectScope ? { project_id: projectScope } : undefined)),
        settleApiCall(() => api.getFleetProvisioner()),
        // The capacity card falls back to the configured generator count from
        // health when there is no live generator inventory.
        healthLoadedRef.current ? Promise.resolve({ ok: false } as const) : settleApiCall(loadHealth),
      ])
      if (!isCurrent()) return
      if (healthRes.ok) setHealth(healthRes.value)
      if (inventoryRes.ok) setInventory(inventoryRes.value)
      if (restartCapsRes.ok) setRestartCapabilities(restartCapsRes.value)
      if (fleetAlertsRes.ok) setFleetAlerts(fleetAlertsRes.value.alerts || [])
      if (fleetAuditRes.ok) setFleetAuditEvents((fleetAuditRes.value.events || []).filter(event => /^(fleet|generator|provisioning)\./.test(event.action) || ['fleet_alert', 'fleet_pool', 'generator', 'provisioning_request', 'provisioning_operation'].includes(event.resource_type)).slice(0, 8))
      else if (!canManageSystem) setFleetAuditEvents([])
      if (fleetCapacityRes.ok) setFleetCapacity(fleetCapacityRes.value)
      if (provisionerRes.ok) setProvisioner(provisionerRes.value)
      recordCardFreshness([
        { cardId: 'generators', ok: inventoryRes.ok && (!canManageSystem || restartCapsRes.ok) },
        { cardId: 'fleet-alerts', ok: fleetAlertsRes.ok },
        ...(canManageSystem ? [{ cardId: 'fleet-audit', ok: fleetAuditRes.ok }] : []),
        { cardId: 'capacity', ok: fleetCapacityRes.ok },
        { cardId: 'generator-metadata', ok: provisionerRes.ok },
      ])
      categoryRefreshedAtRef.current.fleet = Date.now()
      if ([inventoryRes, restartCapsRes, fleetAlertsRes, fleetAuditRes, fleetCapacityRes, provisionerRes].some(result => result.ok)) setLastRefreshed(new Date())
      return
    }

    if (categoryId === 'telemetry') {
      const [apmProfilesRes, monitorPacksRes] = await Promise.all([
        settleApiCall(() => api.getAPMIntegrationProfiles()),
        settleApiCall(() => api.getInfrastructureMonitorPacks()),
      ])
      if (!isCurrent()) return
      if (apmProfilesRes.ok) setApmProfiles(apmProfilesRes.value)
      if (monitorPacksRes.ok) setMonitorPacks(monitorPacksRes.value)
      recordCardFreshness([
        { cardId: 'apm-integrations', ok: apmProfilesRes.ok },
        { cardId: 'monitor-packs', ok: monitorPacksRes.ok },
      ])
      categoryRefreshedAtRef.current.telemetry = Date.now()
      if (apmProfilesRes.ok || monitorPacksRes.ok) setLastRefreshed(new Date())
      return
    }

    if (categoryId === 'alerts') {
      const [fleetAlertsRes, readinessOk, servicesRes] = await Promise.all([
        settleApiCall(() => api.getFleetAlerts()),
        refreshReadiness(),
        settleApiCall(() => api.getSystemServices()),
      ])
      if (!isCurrent()) return
      if (fleetAlertsRes.ok) setFleetAlerts(fleetAlertsRes.value.alerts || [])
      if (servicesRes.ok) setSystemServices(servicesRes.value)
      recordCardFreshness([
        { cardId: 'fleet-alerts', ok: fleetAlertsRes.ok },
        { cardId: 'production-readiness', ok: readinessOk && servicesRes.ok },
      ])
      categoryRefreshedAtRef.current.alerts = Date.now()
      if (fleetAlertsRes.ok || readinessOk || servicesRes.ok) setLastRefreshed(new Date())
      return
    }

    const [scheduleHealthRes, runCalendarRes] = await Promise.all([
      scheduleHealthSkipped ? Promise.resolve(null) : settleApiCall(() => api.getScheduleHealth()),
      settleApiCall(() => api.getRunCalendar({
        from: calendarRange.from.toISOString(),
        to: calendarRange.to.toISOString(),
        project_id: projectScope,
        capacity: true,
        tz: Intl.DateTimeFormat().resolvedOptions().timeZone,
      })),
    ])
    if (!isCurrent()) return
    if (scheduleHealthRes?.ok) setScheduleHealth(scheduleHealthRes.value)
    else if (scheduleHealthRes && !scheduleHealthRes.ok && scheduleHealthRes.forbidden) setScheduleHealthRefused(true)
    if (runCalendarRes.ok) setRunCalendar(runCalendarRes.value)
    // Health the role cannot see (or not yet asked for) does not make the
    // calendar stale.
    const healthSettled = !scheduleHealthRes || scheduleHealthRes.ok || Boolean(scheduleHealthRes.forbidden)
    recordCardFreshness([{ cardId: 'run-calendar', ok: healthSettled && runCalendarRes.ok }])
    categoryRefreshedAtRef.current.schedules = Date.now()
    if (scheduleHealthRes?.ok || runCalendarRes.ok) setLastRefreshed(new Date())
  }), [activeCategoryId, activeProjectId, api, calendarRange.from, calendarRange.to, canManageSystem, loadHealth, recordCardFreshness, refreshReadiness, runCoalescedRefresh, scheduleHealthSkipped])

  const refreshAllCategories = useCallback(async (): Promise<boolean> => {
    if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return false
    const generation = refreshGenerationRef.current
    const projectScope = refreshScopeRef.current
    const active = renderedCategoryRef.current
    const ordered: MonitorCategoryId[] = [
      'overview',
      ...(active !== 'overview' && active !== 'alerts' ? [active] : []),
      ...(['fleet', 'telemetry', 'schedules'] as MonitorCategoryId[]).filter(category => category !== active),
    ]
    for (const category of ordered) {
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return false
      if (generation !== refreshGenerationRef.current || projectScope !== refreshScopeRef.current) return false
      await refresh(category)
      if (generation !== refreshGenerationRef.current || projectScope !== refreshScopeRef.current) return false
    }
    return true
  }, [refresh])

  const handleManualRefresh = useCallback(async () => {
    setManualRefreshing(true)
    try {
      await refresh(activeCategoryId)
    } finally {
      setManualRefreshing(false)
    }
  }, [activeCategoryId, refresh])

  const toggleFleetAlertAck = useCallback(async (alert: FleetAlert) => {
    if (!alert.id) return
    setFleetAlertActionError(null)
    setFleetAlertActionBusy(alert.id)
    try {
      await api.ackFleetAlert(alert.id, { acknowledged: !alert.acknowledged })
      await refresh(activeCategoryId === 'alerts' ? 'alerts' : 'fleet')
    } catch (err) {
      setFleetAlertActionError(err instanceof Error ? err.message : 'Failed to update fleet alert.')
    } finally {
      setFleetAlertActionBusy(null)
    }
  }, [activeCategoryId, api, refresh])

  useEffect(() => {
    const scope = activeProjectId || ''
    if (initializedScopeRef.current === scope) return
    initializedScopeRef.current = scope
    initialRefreshCompleteRef.current = false
    const generation = refreshGenerationRef.current
    void refreshAllCategories().then(completed => {
      if (completed && initializedScopeRef.current === scope && generation === refreshGenerationRef.current) {
        initialRefreshCompleteRef.current = true
      }
    })
  }, [activeProjectId, refreshAllCategories])

  useEffect(() => {
    const rangeKey = `${calendarRange.from.toISOString()}|${calendarRange.to.toISOString()}`
    if (!calendarRefreshRangeRef.current) {
      calendarRefreshRangeRef.current = rangeKey
      return
    }
    if (calendarRefreshRangeRef.current === rangeKey) return
    calendarRefreshRangeRef.current = rangeKey
    void refresh('schedules')
  }, [calendarRange.from, calendarRange.to, refresh])

  useEffect(() => {
    if (renderedCategoryRef.current === activeCategoryId) return
    renderedCategoryRef.current = activeCategoryId
    if (activeCategoryId === 'overview') {
      void refresh('overview')
      return
    }
    const refreshedAt = activeCategoryId === 'alerts'
      ? Math.max(
          categoryRefreshedAtRef.current.alerts ?? 0,
          Math.min(categoryRefreshedAtRef.current.overview ?? 0, categoryRefreshedAtRef.current.fleet ?? 0),
        )
      : (categoryRefreshedAtRef.current[activeCategoryId] ?? 0)
    if (Date.now() - refreshedAt >= CATEGORY_SWITCH_STALE_MS) {
      void refresh(activeCategoryId)
    }
  }, [activeCategoryId, refresh])

  useEffect(() => {
    if (!canManageSystem) {
      setFleetConfiguration(null)
      return undefined
    }
    if (activeCategoryId !== 'fleet') return undefined
    let cancelled = false
    void Promise.allSettled([listClusters(), listFleetPools({ limit: 50 })]).then(([clusters, pools]) => {
      if (cancelled) return
      setFleetConfiguration({
        clusters: clusters.status === 'fulfilled' ? clusters.value?.clusters || [] : [],
        pools: pools.status === 'fulfilled' ? pools.value?.fleet_pools || [] : [],
      })
    })
    return () => { cancelled = true }
  }, [activeCategoryId, canManageSystem, listClusters, listFleetPools])

  useEffect(() => {
    if (activeCategoryId === 'overview' || activeCategoryId === 'alerts') return

    const retryReadiness = () => { void refreshReadiness() }
    retryReadiness()
    const interval = setInterval(retryReadiness, 5000)
    const handleVisibilityChange = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') retryReadiness()
    }
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', handleVisibilityChange)

    return () => {
      clearInterval(interval)
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', handleVisibilityChange)
    }
  }, [activeCategoryId, refreshReadiness])

  useEffect(() => {
    const interval = setInterval(refresh, 5000)

    const handleVisibilityChange = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
        if (initialRefreshCompleteRef.current) refresh()
        else {
          const scope = initializedScopeRef.current
          const generation = refreshGenerationRef.current
          void refreshAllCategories().then(completed => {
            if (completed && initializedScopeRef.current === scope && generation === refreshGenerationRef.current) {
              initialRefreshCompleteRef.current = true
            }
          })
        }
      }
    }

    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', handleVisibilityChange)
    }

    return () => {
      clearInterval(interval)
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', handleVisibilityChange)
      }
    }
  }, [refresh, refreshAllCategories])

  useEffect(() => {
    if (fleetEventSignal <= 0) return
    if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return
    let cancelled = false
    const generation = ++fleetEventGenerationRef.current
    const projectScope = activeProjectId
    void api.getFleetAlerts()
      .then(result => {
        if (cancelled || generation !== fleetEventGenerationRef.current || projectScope !== refreshScopeRef.current) return
        setFleetAlerts(result.alerts || [])
        setLastRefreshed(new Date())
      })
      .catch(() => undefined)
    return () => {
      cancelled = true
    }
  }, [activeProjectId, api, fleetEventSignal])

  useEffect(() => {
    if (!selectedCalendarEventId) return
    if (!runCalendar?.events.some(event => event.id === selectedCalendarEventId)) {
      setSelectedCalendarEventId(null)
    }
  }, [runCalendar, selectedCalendarEventId])

  const shiftCalendar = useCallback((amount: number) => {
    setCalendarAnchor(current => shiftRunCalendarAnchor(current, calendarView, amount))
  }, [calendarView])

  const selectCalendarEvent = useCallback((event: RunCalendarEvent) => {
    setSelectedCalendarEventId(event.id)
    setDetailsFocusTrigger(count => count + 1)
  }, [])

  const openSelectedTest = useCallback(() => {
    if (selectedCalendarEvent?.test_id) {
      onSelectTest?.(selectedCalendarEvent.test_id)
    }
  }, [onSelectTest, selectedCalendarEvent?.test_id])

  const openGeneratorPodRestart = useCallback((generator: SystemInventoryGenerator) => {
    const target = generator.pod_name || generator.target
    setRestartError(null)
    setRestartMessage(null)
    setRestartAction({
      targetType: 'generator',
      scope: 'pod',
      target,
      title: 'Restart Generator Pod',
      description: 'Delete one generator pod and let Kubernetes recreate it.',
      targetLabel: 'Generator pod',
      confirmLabel: 'Restart Pod',
      warning: generator.active_vusers > 0
        ? `${generator.active_vusers.toLocaleString()} active VUsers are currently assigned to this generator.`
        : generator.status === 'connected' || generator.status === 'healthy' || generator.status === 'ready'
          ? 'Idle generator pod restart requested.'
          : 'This generator is not reachable, so Kubernetes state is the source of truth.',
      forceDescription: 'Required for active VUsers or unreachable generators. Active work can be interrupted.',
    })
  }, [])

  const openGeneratorWorkloadRestart = useCallback(() => {
    const target = restartCapabilities?.generator_stateful_set || 'apexload-generator'
    setRestartError(null)
    setRestartMessage(null)
    setRestartAction({
      targetType: 'generator',
      scope: 'workload',
      target,
      title: 'Restart Generator Fleet',
      description: 'Roll the configured generator StatefulSet.',
      targetLabel: 'StatefulSet',
      confirmLabel: 'Restart Fleet',
      warning: generatorActiveVUsers > 0
        ? `${generatorActiveVUsers.toLocaleString()} active VUsers are running across the generator fleet.`
        : 'All generator pods in the StatefulSet will be replaced by Kubernetes.',
      forceDescription: 'Allows the rollout even when generators have active VUsers or runs are active.',
    })
  }, [generatorActiveVUsers, restartCapabilities?.generator_stateful_set])

  const openControllerRestart = useCallback(() => {
    const target = restartCapabilities?.controller_deployment || 'apexload-controller'
    setRestartError(null)
    setRestartMessage(null)
    setRestartAction({
      targetType: 'controller',
      scope: 'workload',
      target,
      title: 'Restart Controller',
      description: 'Roll the configured controller Deployment.',
      targetLabel: 'Deployment',
      confirmLabel: 'Restart Controller',
      warning: 'Any in-flight runs will be marked FAILED if the controller restarts before they complete.',
      forceDescription: 'Allows the rollout while runs are initializing, running, paused, stopping, or in shakeout.',
    })
  }, [restartCapabilities?.controller_deployment])

  const submitRestart = useCallback(async ({ reason, confirmation, force }: DestructiveConfirmation) => {
    if (!restartAction) return
    setRestartLoading(true)
    setRestartError(null)
    try {
      const result = await api.executeRestart({
        target_type: restartAction.targetType,
        scope: restartAction.scope,
        target: restartAction.target,
        reason,
        confirmation,
        force,
      })
      setRestartMessage(result.message || 'Restart requested.')
      setRestartAction(null)
      await refresh()
    } catch (error) {
      setRestartError(restartErrorMessage(error))
    } finally {
      setRestartLoading(false)
    }
  }, [api, refresh, restartAction])

  const capacitySummary = useMemo(() => fleetCapacitySummary(fleetCapacity, health), [fleetCapacity, health])
  const cards = useMemo<MonitorCard[]>(() => [
    {
      id: 'run-monitor-sources',
      title: 'Run monitor sources',
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <path d="M22 12h-4l-3 9L9 3l-3 9H2" />
        </svg>
      ),
      content: (
        <RunMonitorSources
          key={activeProjectId}
          projectId={activeProjectId}
          canManage={canManageProjects}
          showEnableHint={canManageSystem}
          currentHash={currentHash}
          requestedPack={requestedMonitorSourcePack}
          onSummaryChange={handleRunMonitorSourcesSummary}
          onPackBindingsChange={handleSourcePackBindingsChange}
        />
      ),
    },
    // A line icon like the other Overview cards' (a dataset over a chart), not
    // a text abbreviation.
    { id: 'parquet-analysis', title: 'Analysis workspace', icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <ellipse cx="12" cy="5" rx="8" ry="3" />
        <path d="M4 5v6c0 1.66 3.58 3 8 3s8-1.34 8-3V5" />
        <path d="M4 11v6c0 1.66 3.58 3 8 3s8-1.34 8-3v-6" />
      </svg>
    ), content: <AnalysisWorkspace key={activeProjectId} projectId={activeProjectId} canEdit={canManageTests} showEnableHint={canManageSystem} /> },
    {
      id: 'system-health',
      title: 'Control Plane',
      headerBadge: (
        <span className={`monitor-header-badge ${controlPlaneHeaderSeverity}`}>
          {controlPlaneHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          <div className="monitor-row">
            <span className="monitor-label">API</span>
            <span className="monitor-stat">
              <span className={`monitor-indicator ${apiHealthSeverity === 'healthy' ? 'healthy' : 'unknown'}`} />
              <span className="monitor-value">{health?.status || 'Checking…'}</span>
            </span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">WebSocket</span>
            <span className={`monitor-value ${websocketValueClass}`}>
              {websocketLabel}
            </span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">WS Endpoint</span>
            <span className="monitor-value cell-mono">/api/v1/ws</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Tracked Tests</span>
            <span className="monitor-value">{health?.test_count ?? '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">WS Clients</span>
            <span className="monitor-value">{health?.ws_clients ?? '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Generator Inventory</span>
            <span className="monitor-value">{controllerGeneratorInventoryLabel}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Execution</span>
            <span className="monitor-value">{inventory?.controller.execution_mode || '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Instance</span>
            <span className="monitor-value">{displayControllerInstanceName(inventory?.controller.id)}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Address</span>
            <span className="monitor-value cell-mono">{displayControllerAddress(inventory?.controller.address)}</span>
          </div>
          <div className="monitor-build-details"><div className="monitor-build-heading">Versions and build details</div><div className="monitor-build-grid" aria-label="Component versions and build times">
            {componentBuildRows.map(component => (
              <div key={component.id} className="monitor-build-row">
                <span className="monitor-build-name">{component.name}</span>
                <span className="monitor-build-version">{component.version}</span>
                <span className="monitor-build-date" title={component.buildTime}>Built {component.buildTime || component.buildDate}</span>
              </div>
            ))}
          </div>
          </div>
          {canRestart && restartCapabilities?.supports.controller_workload && (
            <div className="monitor-action-row">
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={openControllerRestart}
              >
                Restart Controller
              </button>
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'threshold-alerts',
      title: 'Recent SLA Threshold Alerts',
      headerBadge: (
        <span className={`monitor-header-badge ${thresholdAlertHeaderSeverity}`}>
          {thresholdAlertHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M22 12h-4l-3 9L9 3l-3 9H2" />
        </svg>
      ),
      content: <ThresholdIncidentPanel projectId={activeProjectId} canManage={canManageSystem} onSelectTest={onSelectTest} onHealth={setIncidentStatus} currentHash={currentHash} />,
    },
    {
      id: 'production-readiness',
      title: 'Readiness & Services',
      headerBadge: (
        <span className={`monitor-header-badge ${readinessServicesHeaderSeverity}`}>
          {readinessServicesHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M20 13c0 5-3.5 7.5-8 9-4.5-1.5-8-4-8-9V5l8-3 8 3v8Z" />
          <path d="m9 12 2 2 4-5" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          <div className="monitor-row">
            <span className="monitor-label">Ready Checks</span>
            <span className="monitor-value">{systemReadiness ? `${readinessReadyCount}/${readinessDisplayedCheckCount}` : '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Degraded</span>
            <span className={`monitor-value ${readinessDegradedCount > 0 ? 'telemetry-text-warning' : ''}`}>{systemReadiness ? readinessDegradedCount : '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Blocked</span>
            <span className={`monitor-value ${readinessBlockedCount > 0 ? 'text-danger' : ''}`}>{systemReadiness ? readinessBlockedCount : '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Services</span>
            <span className={`monitor-value ${servicesHeaderSeverity === 'warning' ? 'telemetry-text-warning' : ''}`}>{servicesHeaderLabel}</span>
          </div>
          <InfrastructureReadinessList readiness={systemReadiness} fetchState={readinessFetchState} />
          {systemReadiness ? (
            <div className="monitor-warning-list">
              {readinessFailureChecks.map(check => (
                  <p key={check.name} className={check.status === 'not_ready' ? 'text-danger' : ''}>
                    {formatReadinessCheckName(check.name)}: {check.message}
                  </p>
              ))}
              {readinessFetchState === 'loaded' && allConfiguredReadinessChecksPassing && hasAllRequiredInfrastructureChecks && <p>All configured production readiness checks are passing.</p>}
            </div>
          ) : (
            <p className="monitor-hint">
              {readinessFetchState === 'error'
                ? 'Unable to load /api/v1/system/readiness. Retrying automatically.'
                : 'Waiting for /api/v1/system/readiness.'}
            </p>
          )}
          {activeCategoryId === 'alerts' && serviceIssueCount === 0 && (backendServices.length > 0 || frontendServices.length > 0) ? (
            <details className="monitor-healthy-services-disclosure">
              <summary>Active service endpoints ({activeServiceCount}/{activeServices.length})</summary>
              <ActiveServicesList
                backendServices={backendServices}
                frontendServices={frontendServices}
                endpointAvailable={Boolean(systemServices)}
              />
            </details>
          ) : (
            <ActiveServicesList
              backendServices={backendServices}
              frontendServices={frontendServices}
              endpointAvailable={Boolean(systemServices)}
            />
          )}
        </div>
      ),
    },
    {
      id: 'telemetry-diagnostics',
      title: 'Telemetry Diagnostics',
      headerBadge: (
        <span className={`monitor-header-badge ${telemetryHeaderSeverity}`}>
          {telemetryHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0Z" />
          <line x1="12" y1="9" x2="12" y2="13" />
          <line x1="12" y1="17" x2="12.01" y2="17" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          {telemetryDiagnostics.length === 0 ? (
            <p className="monitor-hint">No sampled telemetry diagnostics received. Compact metrics updates remain on the hot path until degradation occurs.</p>
          ) : (
          <button type="button" className="telemetry-summary-card" aria-label="Open telemetry diagnostics" onClick={() => setIsTelemetryModalOpen(true)}>
              <div className="telemetry-summary-metrics">
                <div className="telemetry-summary-metric">
                  <span className={`telemetry-summary-value ${telemetryDangerCount > 0 ? 'text-danger' : ''}`}>{telemetryDangerCount}</span>
                  <span className="telemetry-summary-label">Danger</span>
                </div>
                <div className="telemetry-summary-metric">
                  <span className={`telemetry-summary-value ${telemetryWarningCount > 0 ? 'telemetry-text-warning' : ''}`}>{telemetryWarningCount}</span>
                  <span className="telemetry-summary-label">Warning</span>
                </div>
                <div className="telemetry-summary-metric">
                  <span className="telemetry-summary-value">{telemetryDiagnostics.length}</span>
                  <span className="telemetry-summary-label">Total</span>
                </div>
              </div>
              <div className="telemetry-summary-details">
                <div className="telemetry-summary-headline">
                  <span className="telemetry-summary-label">{telemetryFocusLabel}</span>
                  <span className={`telemetry-diagnostic-badge ${telemetryFocusEntry ? telemetryDiagnosticSeverityClass(telemetryFocusEntry.diagnostic.severity) : 'healthy'}`}>
                    {telemetryFocusEntry?.diagnostic.severity || 'No diagnostic samples'}
                  </span>
                  <span className="telemetry-diagnostic-time">{telemetryFocusEntry ? formatTelemetryDiagnosticTime(telemetryFocusEntry.timestamp) : 'No issues'}</span>
                </div>
                <div className="telemetry-diagnostic-summary">
                  {telemetryFocusEntry ? `${telemetryFocusEntry.test_name || telemetryFocusEntry.test_id}: ${telemetryFocusEntry.diagnostic.summary}` : 'No issues detected.'}
                </div>
                <div className="telemetry-summary-cta">View details</div>
              </div>
            </button>
          )}
        </div>
      ),
    },
    {
      id: 'apm-integrations',
      title: 'APM Profiles',
      headerBadge: (
        <span className={`monitor-header-badge ${apmHeaderSeverity}`}>
          {apmHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M4 18V6" />
          <path d="M20 18V6" />
          <path d="M8 6h8" />
          <path d="M8 18h8" />
          <path d="M12 6v12" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          {!apmProfiles ? (
            <p className="monitor-hint">Waiting for /api/v1/integrations/apm/profiles.</p>
          ) : (
            <>
              <div className="telemetry-correlation-strip">
                <span className="telemetry-correlation-item">
                  <span className="monitor-label">Propagation</span>
                  <span className="monitor-value">{apmProfiles.generic_correlation.propagation}</span>
                </span>
                <span className="telemetry-correlation-item">
                  <span className="monitor-label">Correlation fields</span>
                  <span className="telemetry-signal-chips">
                    {apmProfiles.generic_correlation.correlation_fields.slice(0, 4).map(field => (
                      <code key={field} className="telemetry-code-chip">{field}</code>
                    ))}
                  </span>
                </span>
              </div>
              <div className="monitor-scroll-area" tabIndex={0} role="region" aria-label="Supported APM integration profiles">
                <table className="telemetry-catalog-table">
                  <caption className="sr-only">Supported APM integration profiles</caption>
                  <thead>
                    <tr>
                      <th scope="col">Profile</th>
                      <th scope="col">Status</th>
                      <th scope="col">Signals & requirements</th>
                      <th scope="col">Configuration</th>
                    </tr>
                  </thead>
                  <tbody>
                    {apmProfiles.profiles.map(profile => {
                      const row = buildAPMProfileRowModel(profile, telemetryCatalogContext)
                      return (
                        <tr key={row.id} data-profile-id={row.id}>
                          <td data-label="Profile">
                            <div className="telemetry-catalog-primary">
                              <strong>{row.name}</strong>
                              <span className="telemetry-catalog-subtitle">{row.subtitle}</span>
                            </div>
                          </td>
                          <td data-label="Status">
                            <span className={`telemetry-status-pill ${row.badge.tone}`}>
                              {row.badge.label}
                            </span>
                          </td>
                          <td data-label="Signals & requirements">
                            {row.signals.length > 0 && (
                              <div className="telemetry-signal-chips">
                                {row.signals.map(signal => (
                                  <span key={signal} className="telemetry-signal-chip">{signal}</span>
                                ))}
                              </div>
                            )}
                            <p className="telemetry-prereq-note">{row.requirementText}</p>
                          </td>
                          <td data-label="Configuration">
                            <div className="telemetry-catalog-actions">
                              {row.actions.map(action => renderTelemetryCatalogAction(action, `apm-${row.id}`))}
                            </div>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              <div className="telemetry-card-footer">
                <p className="monitor-status-note">
                  Configuration status does not confirm delivery. Run a test, then find its test ID or trace ID in the destination to verify ingestion.
                </p>
                <a
                  className="related-link"
                  href={preserveWorkspaceScopeHref(
                    canManageSystem ? '#/docs?guide=admin-guide&article=telemetry' : '#/docs?guide=user-guide&article=dynatrace',
                    currentHash,
                  )}
                >
                  Telemetry setup guide
                </a>
              </div>
            </>
          )}
        </div>
      ),
    },
    {
      id: 'monitor-packs',
      title: 'Monitor Packs',
      headerBadge: (
        <span className={`monitor-header-badge ${monitorPackHeaderSeverity}`}>
          {monitorPackHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <rect x="3" y="4" width="18" height="14" rx="2" />
          <path d="M7 20h10" />
          <path d="M9 9h.01" />
          <path d="M13 9h4" />
          <path d="M9 13h.01" />
          <path d="M13 13h4" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          {!monitorPacks ? (
            <p className="monitor-hint">Waiting for /api/v1/monitoring/packs.</p>
          ) : (
            <>
              <div className={`telemetry-summary-metrics${monitorPackPreviewCount > 0 ? ' telemetry-summary-metrics-4' : ''}`}>
                <div className="telemetry-summary-metric">
                  <span className="telemetry-summary-value">{monitorPackSupportedCount}</span>
                  <span className="telemetry-summary-label">Native</span>
                </div>
                <div className="telemetry-summary-metric">
                  <span className="telemetry-summary-value">{monitorPackContractCount}</span>
                  <span className="telemetry-summary-label">Contracts</span>
                </div>
                {monitorPackPreviewCount > 0 && (
                  <div className="telemetry-summary-metric">
                    <span className="telemetry-summary-value">{monitorPackPreviewCount}</span>
                    <span className="telemetry-summary-label">Preview</span>
                  </div>
                )}
                <div className="telemetry-summary-metric">
                  <span className="telemetry-summary-value">{monitorPackCount}</span>
                  <span className="telemetry-summary-label">Total</span>
                </div>
              </div>
              <div className="telemetry-filter-bar" role="group" aria-label="Filter monitor packs by support tier">
                {[
                  { id: 'all' as const, label: `All (${monitorPackCount})` },
                  { id: 'supported' as const, label: `Native (${monitorPackSupportedCount})` },
                  { id: 'integration_contract' as const, label: `Contracts (${monitorPackContractCount})` },
                  ...(monitorPackPreviewCount > 0
                    ? [{ id: 'preview' as const, label: `Preview (${monitorPackPreviewCount})` }]
                    : []),
                ].map(filter => (
                  <button
                    key={filter.id}
                    type="button"
                    aria-pressed={activeMonitorPackTierFilter === filter.id}
                    className={`telemetry-filter-pill${activeMonitorPackTierFilter === filter.id ? ' active' : ''}`}
                    onClick={() => setMonitorPackTierFilter(filter.id)}
                  >
                    {filter.label}
                  </button>
                ))}
              </div>
              <div className="monitor-scroll-area" tabIndex={0} role="region" aria-label="Infrastructure monitor packs">
                {filteredMonitorPacks.length === 0 ? (
                  <p className="monitor-hint">No monitor packs match the selected filter.</p>
                ) : (
                  <table className="telemetry-catalog-table">
                    <caption className="sr-only">Infrastructure monitor packs</caption>
                    <thead>
                      <tr>
                        <th scope="col">Pack & source</th>
                        <th scope="col">Support tier</th>
                        <th scope="col">Signals & prerequisites</th>
                        <th scope="col">Configuration</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredMonitorPacks.map(pack => {
                        const row = buildMonitorPackRowModel(pack, telemetryCatalogContext)
                        return (
                          <tr key={row.id} data-pack-id={row.id}>
                            <td data-label="Pack & source">
                              <div className="telemetry-catalog-primary">
                                <strong>{row.name}</strong>
                                <span className="telemetry-catalog-subtitle">{row.subtitle}</span>
                                {(row.activeSourceCount > 0 || row.allowedCollectorCount > 0) && (
                                  <div className="telemetry-signal-chips">
                                    {row.activeSourceCount > 0 && (
                                      <span className="telemetry-binding-pill">
                                        {row.activeSourceCount} source{row.activeSourceCount === 1 ? '' : 's'}
                                      </span>
                                    )}
                                    {row.allowedCollectorCount > 0 && (
                                      <span className="telemetry-binding-pill">Collector ready</span>
                                    )}
                                  </div>
                                )}
                              </div>
                            </td>
                            <td data-label="Support tier">
                              <span className={`telemetry-status-pill ${row.badge.tone}`}>
                                {row.badge.label}
                              </span>
                            </td>
                            <td data-label="Signals & prerequisites">
                              {row.signals.length > 0 && (
                                <div className="telemetry-signal-chips">
                                  {row.signals.map(signal => (
                                    <span key={signal} className="telemetry-signal-chip">{signal}</span>
                                  ))}
                                </div>
                              )}
                              <p className="telemetry-prereq-note">{row.prerequisiteText}</p>
                            </td>
                            <td data-label="Configuration">
                              <div className="telemetry-catalog-actions">
                                {row.actions.map(action => renderTelemetryCatalogAction(action, `pack-${row.id}`))}
                              </div>
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                )}
              </div>
            </>
          )}
        </div>
      ),
    },
    {
      id: 'capacity',
      title: 'Capacity',
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M3 3v18h18" />
          <path d="m19 9-5 5-4-4-3 3" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          {(() => {
            const totalSlots = (fleetCapacity?.active_slots || 0) + (fleetCapacity?.available_slots || 0) + (fleetCapacity?.reserved_slots || 0)
            const usedSlots = (fleetCapacity?.active_slots || 0) + (fleetCapacity?.reserved_slots || 0)
            const usagePct = totalSlots > 0 ? Math.round((usedSlots / totalSlots) * 100) : 0
            return totalSlots > 0 && capacitySummary.hasLiveInventory ? (
              <div className="capacity-gauge">
                <div className="capacity-gauge-header">
                  <span className="capacity-gauge-label">Utilization</span>
                  <span className={`capacity-gauge-pct ${usagePct > 85 ? 'text-danger' : usagePct > 60 ? 'telemetry-text-warning' : ''}`}>{usagePct}%</span>
                </div>
                <div className="capacity-gauge-track">
                  <span className={`capacity-gauge-fill ${usagePct > 85 ? 'over' : ''}`} style={{ width: `${Math.min(100, usagePct)}%` }} />
                </div>
                <div className="capacity-gauge-legend">
                  <span>{usedSlots.toLocaleString()} used</span>
                  <span>{(fleetCapacity?.available_slots || 0).toLocaleString()} available</span>
                </div>
              </div>
            ) : null
          })()}
          {provisioner && (
            <div className="monitor-row" data-testid="fleet-provisioner">
              <span className="monitor-label">Generator Provisioning</span>
              <span className="monitor-value" title={provisioner.description}>
                <span className={`status-badge ${provisioner.can_provision ? 'status-running' : 'status-idle'}`}>
                  {provisioner.can_provision ? 'on-demand' : 'static fleet'}
                </span>
                {/* The built-in provisioner's name only repeats the badge. */}
                {provisioner.name.replace(/[-_]+/g, ' ').toLowerCase() !== (provisioner.can_provision ? 'on-demand' : 'static fleet') && <>{' '}{provisioner.name}</>}
                {provisioner.supported_regions && provisioner.supported_regions.length > 0 && (
                  <span className="cell-muted"> · {provisioner.supported_regions.join(', ')}</span>
                )}
              </span>
            </div>
          )}
          <div className="monitor-row">
            <span className="monitor-label">Effective Available</span>
            <span className="monitor-value">{capacitySummary.effectiveAvailable?.toLocaleString() ?? '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Eligible Generators</span>
            <span className="monitor-value">{capacitySummary.eligibleLabel}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Active Slots</span>
            <span className="monitor-value">{fleetCapacity?.active_slots?.toLocaleString() ?? '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Reserved Slots</span>
            <span className="monitor-value">{fleetCapacity?.reserved_slots?.toLocaleString() ?? '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Project Active Slots</span>
            <span className="monitor-value">{fleetCapacity?.project_active_slots?.toLocaleString() ?? '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Project Pending Slots</span>
            <span className={`monitor-value ${(fleetCapacity?.project_pending_slots || 0) > 0 ? 'telemetry-text-warning' : ''}`}>{fleetCapacity?.project_pending_slots?.toLocaleString() ?? '-'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Source</span>
            <span className="monitor-value">{capacitySummary.sourceLabel}</span>
          </div>
          {/* Usage is information, not a fault: neutral rows, unlike rejection reasons below. */}
          {fleetCapacity?.project_slots?.length ? fleetCapacity.project_slots.slice(0, 3).map(slots => (
            <div className="monitor-row" key={slots.project_id}>
              <span className="monitor-label">{slots.project_name || slots.project_id}</span>
              <span className="monitor-value">{slots.active_slots.toLocaleString()} active / {slots.pending_slots.toLocaleString()} pending slots ({slots.fair_share_tier})</span>
            </div>
          )) : null}
          {fleetCapacity?.pending_runs?.length ? <div className="monitor-warning-list"><strong>Pending runs</strong>{fleetCapacity.pending_runs.map(run => <p key={run.id}><button type="button" className="btn btn-secondary btn-sm" onClick={() => onSelectTest?.(run.id)} disabled={!onSelectTest}>{run.name || run.id}</button> · {run.status} · {run.vusers.toLocaleString()} slots</p>)}</div> : null}
          {fleetCapacity?.compatible_features?.length ? (
            <div className="monitor-row">
              <span className="monitor-label">Features</span>
              <span className="monitor-value">{fleetCapacity.compatible_features.slice(0, 4).join(', ')}</span>
            </div>
          ) : null}
          {fleetCapacity?.rejection_reasons?.length ? (
            <div className="monitor-warning-list">
              {fleetCapacity.rejection_reasons.slice(0, 4).map(reason => <p key={reason}>{reason}</p>)}
            </div>
          ) : null}
          {health?.capacity_availability?.warnings?.length ? (
            <div className="monitor-warning-list">
              {health.capacity_availability.warnings.map(warning => <p key={warning}>{warning}</p>)}
            </div>
          ) : null}
        </div>
      ),
    },
    {
      id: 'generators',
      title: 'Generators',
      headerBadge: (
        <span className={`monitor-header-badge ${generatorHeaderSeverity}`}>
          {generatorHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <rect x="4" y="4" width="16" height="16" rx="2" ry="2" />
          <rect x="9" y="9" width="6" height="6" />
          <line x1="9" y1="1" x2="9" y2="4" />
          <line x1="15" y1="1" x2="15" y2="4" />
          <line x1="9" y1="20" x2="9" y2="23" />
          <line x1="15" y1="20" x2="15" y2="23" />
          <line x1="20" y1="9" x2="23" y2="9" />
          <line x1="20" y1="14" x2="23" y2="14" />
          <line x1="1" y1="9" x2="4" y2="9" />
          <line x1="1" y1="14" x2="4" y2="14" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          {generators.length ? (
          <button type="button" className="telemetry-summary-card" aria-label="Open generator inventory" onClick={() => setIsGeneratorsModalOpen(true)}>
              <div className="telemetry-summary-metrics">
                <div className="telemetry-summary-metric">
                  <span className={`telemetry-summary-value ${generatorConnectedCount > 0 ? 'text-success' : ''}`}>{generatorConnectedCount}</span>
                  <span className="telemetry-summary-label">Online</span>
                </div>
                <div className="telemetry-summary-metric">
                  <span className={`telemetry-summary-value ${generatorIssueCount > 0 ? 'telemetry-text-warning' : ''}`}>{generatorIssueCount}</span>
                  <span className="telemetry-summary-label">Issues</span>
                </div>
                <div className="telemetry-summary-metric">
                  <span className="telemetry-summary-value">{generatorAvailableCapacity.toLocaleString()}</span>
                  <span className="telemetry-summary-label">Capacity</span>
                </div>
              </div>
              <div className="telemetry-summary-details">
                <div className="telemetry-summary-headline">
                  <span className={`telemetry-diagnostic-badge ${generatorIssueCount > 0 ? 'warning' : 'healthy'}`}>
                    {generatorIssueCount > 0 ? `${generatorIssueCount} issue${generatorIssueCount === 1 ? '' : 's'}` : 'all connected'}
                  </span>
                  <span className="telemetry-diagnostic-time">{generators.length} generator{generators.length === 1 ? '' : 's'}</span>
                </div>
                <div className="telemetry-diagnostic-summary">
                  {generatorActiveVUsers.toLocaleString()} active VUsers across {generators.length} generator{generators.length === 1 ? '' : 's'}.
                </div>
                <div className="telemetry-summary-cta">View details</div>
              </div>
            </button>
          ) : (
            <div className="monitor-hint">
              <p>
                {inventory?.execution_mode === 'distributed'
                  ? 'No generator inventory was returned by the controller.'
                  : 'Local mode is active: runs use the controller’s in-process engine.'}
                {inventory?.execution_mode !== 'distributed' && !canManageSystem && ' An administrator can configure distributed generator targets.'}
              </p>
              {inventory?.execution_mode !== 'distributed' && canManageSystem && (
                <div className="monitor-inline-link-row">
                  <a className="related-link" href={settingsHref('cloud', currentHash)}>Configure distributed generator targets</a>
                </div>
              )}
              {Boolean(fleetConfiguration && (fleetConfiguration.clusters.length || fleetConfiguration.pools.length)) && (() => {
                const clusterLabels = buildConfiguredClusterLabelMap(fleetConfiguration!.clusters)
                const poolLabels = buildConfiguredPoolLabelMap(fleetConfiguration!.pools)
                return (
                <div className="fleet-configured-sources" aria-label="Configured clusters and pools">
                  <strong>Configured, not reporting generators yet</strong>
                  <ul>
                    {fleetConfiguration!.clusters.map(cluster => (
                      <li key={`cluster-${cluster.id}`}>
                        <span>Cluster <strong>{cluster.name}</strong> · {cluster.kind} · {cluster.last_check_status ? `last test: ${cluster.last_check_status}` : 'not tested yet'}</span>
                        <a className="related-link" href={settingsHref('clusters', currentHash, cluster.id)} aria-label={`Open cluster ${clusterLabels.get(cluster.id) ?? ((cluster.name || '').trim() || cluster.id)} in Settings`}>Open</a>
                      </li>
                    ))}
                    {fleetConfiguration!.pools.map(pool => (
                      <li key={`pool-${pool.id}`}>
                        <span>Pool <strong>{pool.name}</strong> · {pool.cloud_provider}{pool.region ? ` · ${pool.region}` : ''} · {pool.status}</span>
                        <a className="related-link" href={settingsHref('pools', currentHash, pool.id)} aria-label={`Open pool ${poolLabels.get(pool.id) ?? ((pool.name || '').trim() || pool.id)} in Settings`}>Open</a>
                      </li>
                    ))}
                  </ul>
                </div>
                )
              })()}
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'fleet-alerts',
      title: 'Fleet Alerts',
      headerBadge: (
        <span className={`monitor-header-badge ${fleetAlertHeaderSeverity}`}>
          {fleetAlertHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0Z" />
          <line x1="12" y1="9" x2="12" y2="13" />
          <line x1="12" y1="17" x2="12.01" y2="17" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          {fleetAlertList.length === 0 ? (
            <p className="monitor-hint">
              {fleetAlertsUnknown
                ? 'Fleet alert status is unavailable; the alert feed has not been retrieved.'
                : generators.length ? 'No fleet placement alerts detected from live generator inventory.' : 'No generator inventory available for fleet alert evaluation.'}
            </p>
          ) : (
            <>
              {fleetAlertActionError && <p className="monitor-action-message text-danger">{fleetAlertActionError}</p>}
              {fleetAlertList.length > FLEET_ALERT_PAGE && (
                <div className="fleet-alert-filters" role="search" aria-label="Filter fleet alerts">
                  <label>Find<input type="search" autoComplete="off" value={fleetAlertFilter.query} placeholder="Generator or summary" onChange={event => setFleetAlertFilter(current => ({ ...current, query: event.target.value, limit: FLEET_ALERT_PAGE }))} /></label>
                  <label>Severity<select value={fleetAlertFilter.severity} onChange={event => setFleetAlertFilter(current => ({ ...current, severity: event.target.value, limit: FLEET_ALERT_PAGE }))}><option value="all">All</option><option value="danger">Critical</option><option value="warning">Warning</option></select></label>
                  <label>Status<select value={fleetAlertFilter.status} onChange={event => setFleetAlertFilter(current => ({ ...current, status: event.target.value, limit: FLEET_ALERT_PAGE }))}><option value="open">Not acknowledged</option><option value="acknowledged">Acknowledged</option><option value="all">All</option></select></label>
                  <span role="status">Showing {visibleFleetAlerts.length} of {filteredFleetAlerts.length} matching ({fleetAlertList.length} total)</span>
                </div>
              )}
              {fleetAlertList.length > FLEET_ALERT_PAGE && filteredFleetAlerts.length === 0 ? (
                <p className="monitor-hint">No alerts match these filters.</p>
              ) : (
                <div className="monitor-scroll-area" tabIndex={0} role="region" aria-label="Fleet alerts list">
                  <div className="monitor-warning-list">
                    {(fleetAlertList.length > FLEET_ALERT_PAGE ? visibleFleetAlerts : fleetAlertList).map(alert => (
                      <div key={alert.id || `${alert.type}:${alert.target}`} className="monitor-warning-row">
                        <p className={alert.severity === 'danger' ? 'text-danger' : ''}>
                          {alert.summary}
                          {alert.acknowledged ? <span className="monitor-alert-ack">acknowledged</span> : null}
                        </p>
                        {canManageSystem && alert.id ? (
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            disabled={fleetAlertActionBusy === alert.id}
                            onClick={() => void toggleFleetAlertAck(alert)}
                            aria-label={`${alert.acknowledged ? 'Clear acknowledgement of' : 'Acknowledge'} ${alert.target || alert.summary}`}
                          >
                            {fleetAlertActionBusy === alert.id ? 'Saving…' : alert.acknowledged ? 'Clear' : 'Ack'}
                          </button>
                        ) : null}
                      </div>
                    ))}
                  </div>
                </div>
              )}
              {fleetAlertList.length > FLEET_ALERT_PAGE && visibleFleetAlerts.length < filteredFleetAlerts.length && (
                <div className="monitor-inline-link-row">
                  <button type="button" className="btn btn-secondary btn-sm" onClick={() => setFleetAlertFilter(current => ({ ...current, limit: current.limit + FLEET_ALERT_PAGE }))}>Show {Math.min(FLEET_ALERT_PAGE, filteredFleetAlerts.length - visibleFleetAlerts.length)} more</button>
                </div>
              )}
            </>
          )}
        </div>
      ),
    },
    {
      id: 'fleet-audit',
      title: 'Fleet Audit',
      headerBadge: (
        <span className={`monitor-header-badge ${fleetAuditHeaderSeverity}`}>
          {fleetAuditHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8Z" />
          <path d="M14 2v6h6" />
          <path d="M8 13h8" />
          <path d="M8 17h5" />
          <path d="M8 9h1" />
        </svg>
      ),
      content: (
        <div className="monitor-body">
          {!canManageSystem ? (
            <p className="monitor-hint">System admin access is required to view fleet audit activity.</p>
          ) : <><AuditEventTable events={fleetAuditEvents} emptyMessage="No recent fleet audit activity was returned." emptyHint={null} /><a className="related-link" href={settingsHref('audit', currentHash)}>Filter and export audit history</a></>}

        </div>
      ),
    },
    {
      id: 'run-calendar',
      title: 'Run Calendar',
      headerBadge: (
        <span className={`monitor-header-badge ${calendarHeaderSeverity}`}>
          {calendarHeaderLabel}
        </span>
      ),
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <rect x="3" y="4" width="18" height="18" rx="2" />
          <line x1="16" y1="2" x2="16" y2="6" />
          <line x1="8" y1="2" x2="8" y2="6" />
          <line x1="3" y1="10" x2="21" y2="10" />
          <path d="M8 14h.01" />
          <path d="M12 14h.01" />
          <path d="M16 14h.01" />
          <path d="M8 18h.01" />
          <path d="M12 18h.01" />
        </svg>
      ),
      content: (
        <RunCalendarPanel
          calendar={runCalendar}
          events={calendarEvents}
          model={calendarModel}
          view={calendarView}
          anchor={calendarAnchor}
          filter={calendarFilter}
          showQueued={showQueuedRuns}
          onShowQueuedChange={setShowQueuedRuns}
          onShowDay={date => { setCalendarAnchor(date); setCalendarView('day'); setSelectedCalendarEventId(null) }}
          capacityReservations={<TimeslotsPanel projectId={activeProject?.id} canManage={canManageSystem} currentHash={currentHash} onSummaryChange={handleTimeslotsSummary} />}
          selectedEvent={selectedCalendarEvent}
          showInlineDetails={rightRailCollapsed}
          canOpenSelectedTest={Boolean(selectedCalendarEvent?.test_id && onSelectTest)}
          onPrevious={() => shiftCalendar(-1)}
          onNext={() => shiftCalendar(1)}
          onToday={() => setCalendarAnchor(new Date())}
          onViewChange={setCalendarView}
          onFilterChange={setCalendarFilter}
          onSelectEvent={selectCalendarEvent}
          onCloseDetails={() => setSelectedCalendarEventId(null)}
          onOpenSelectedTest={openSelectedTest}
          onScheduleForDate={onScheduleForDate}
        />
      ),
    },
    {
      id: 'collectors',
      title: 'Monitoring Collectors',
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M4 11a9 9 0 0 1 9 9" />
          <path d="M4 4a16 16 0 0 1 16 16" />
          <circle cx="5" cy="19" r="1" />
        </svg>
      ),
      content: (
        <MonitoringCollectorsCard
          projectId={activeProject?.id}
          canManage={canManageSystem}
          currentHash={currentHash}
          requestedCreatePack={requestedCollectorPack}
          onSummaryChange={handleCollectorsSummary}
          onPackBindingsChange={handleCollectorAllowedPacksChange}
        />
      ),
    },
    {
      id: 'elk-connections',
      title: 'Elastic (ELK) Connections',
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <ellipse cx="12" cy="5" rx="9" ry="3" />
          <path d="M3 5v14a9 3 0 0 0 18 0V5" />
          <path d="M3 12a9 3 0 0 0 18 0" />
        </svg>
      ),
      content: <ELKConnectionsCard summaryOnly projectId={activeProject?.id} canManage={canManageSystem || canManageProjects} canView={canManageTests || canManageProjects || canManageSystem} currentHash={currentHash} onSummaryChange={handleELKSummary} />,
    },
    {
      id: 'dynatrace-connections',
      title: 'Dynatrace SaaS Connections',
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <circle cx="12" cy="12" r="3" />
          <path d="M12 2v4m0 12v4M4.93 4.93l2.83 2.83m8.48 8.48 2.83 2.83M2 12h4m12 0h4M4.93 19.07l2.83-2.83m8.48-8.48 2.83-2.83" />
        </svg>
      ),
      content: <DynatraceConnectionsCard summaryOnly projectId={activeProject?.id} canManage={canManageSystem || canManageProjects} currentHash={currentHash} onSummaryChange={handleDynatraceSummary} />,
    },
    {
      id: 'prometheus-test-connections',
      title: 'Prometheus test monitoring',
      icon: (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <path d="M3 3v18h18" />
          <path d="m7 15 4-4 3 3 5-6" />
        </svg>
      ),
      content: <PrometheusConnectionsCard summaryOnly projectId={activeProject?.id} canManage={canManageSystem || canManageProjects} currentHash={currentHash} onSummaryChange={handlePrometheusSummary} />,
    },

  ], [capacitySummary, activeCategoryId, activeMonitorPackTierFilter, activeProjectId, activeProject?.id, activeServiceCount, activeServices.length, allConfiguredReadinessChecksPassing, apiHealthSeverity, apmHeaderLabel, apmHeaderSeverity, apmProfiles, backendServices, calendarAnchor, calendarEvents, calendarFilter, calendarHeaderLabel, calendarHeaderSeverity, calendarModel, calendarView, showQueuedRuns, canManageTests, canManageProjects, canManageSystem, canRestart, componentBuildRows, controlPlaneHeaderLabel, controlPlaneHeaderSeverity, controllerGeneratorInventoryLabel, currentHash, filteredMonitorPacks, fleetAlertActionBusy, fleetAlertActionError, fleetAlertHeaderLabel, fleetAlertHeaderSeverity, fleetAlertList, fleetAlertsUnknown, fleetAlertFilter.query, fleetAlertFilter.severity, fleetAlertFilter.status, filteredFleetAlerts, visibleFleetAlerts, fleetConfiguration, fleetAuditEvents, fleetAuditHeaderLabel, fleetAuditHeaderSeverity, fleetCapacity, frontendServices, generatorActiveVUsers, generatorAvailableCapacity, generatorConnectedCount, generatorHeaderLabel, generatorHeaderSeverity, generatorIssueCount, generators.length, handleCollectorAllowedPacksChange, handleCollectorsSummary, handleDynatraceSummary, handleELKSummary, handlePrometheusSummary, handleRunMonitorSourcesSummary, handleSourcePackBindingsChange, handleTimeslotsSummary, hasAllRequiredInfrastructureChecks, health, inventory, monitorPackContractCount, monitorPackCount, monitorPackHeaderLabel, monitorPackHeaderSeverity, monitorPackPreviewCount, monitorPackSupportedCount, monitorPacks, onScheduleForDate, onSelectTest, openControllerRestart, openSelectedTest, provisioner, readinessBlockedCount, readinessDegradedCount, readinessDisplayedCheckCount, readinessFailureChecks, readinessFetchState, readinessReadyCount, readinessServicesHeaderLabel, readinessServicesHeaderSeverity, renderTelemetryCatalogAction, requestedCollectorPack, requestedMonitorSourcePack, restartCapabilities?.supports.controller_workload, rightRailCollapsed, runCalendar, selectCalendarEvent, selectedCalendarEvent, serviceIssueCount, servicesHeaderLabel, servicesHeaderSeverity, shiftCalendar, systemReadiness, systemServices, telemetryCatalogContext, telemetryDangerCount, telemetryHeaderLabel, telemetryHeaderSeverity, telemetryFocusEntry, telemetryFocusLabel, telemetryDiagnostics, telemetryWarningCount, thresholdAlertHeaderLabel, thresholdAlertHeaderSeverity, toggleFleetAlertAck, websocketLabel, websocketValueClass])

  useEffect(() => {
    setCardOrder(prev => {
      const next = mergeOrder(prev, cards.map(card => card.id))
      return next.length === prev.length && next.every((id, index) => id === prev[index]) ? prev : next
    })
  }, [cards])

  useEffect(() => {
    writeStoredJSON('apexload.monitoring.cardOrder', cardOrder)
  }, [cardOrder])

  const orderedCards = useMemo(() => {
    const byId = new Map(cards.map(card => [card.id, card]))
    return mergeOrder(cardOrder, cards.map(card => card.id))
      .map(id => byId.get(id))
      .filter((card): card is MonitorCard => Boolean(card))
  }, [cards, cardOrder])

  const activeCategory = MONITOR_CATEGORIES.find(category => category.id === activeCategoryId) ?? MONITOR_CATEGORIES[0]
  // A gated-off analysis card stays as a one-line note, so the capability is discoverable.
  const activeCategoryCardIds = new Set<string>(activeCategory.cardIds)
  // Readiness leads; a gated-off analysis note trails the cards that have content.
  const cardRank = (card: MonitorCard) => card.id === 'production-readiness' ? -1 : card.id === 'parquet-analysis' && !nativeAnalysisAvailable ? 1 : 0
  const activeVisibleCards = orderedCards.filter(card => activeCategoryCardIds.has(card.id)).sort((a, b) => cardRank(a) - cardRank(b))

  const monitorCategoryControls = useMemo(() => (
    <TabList className="monitor-tab-row topbar-page-section-toggle" role="tablist" onKeyDown={handleTabKey} aria-label="Monitor categories">
      {MONITOR_CATEGORIES.map(category => (
        <button
          key={category.id}
          type="button"
          role="tab"
          data-monitor-category={category.id}
          tabIndex={category.id === activeCategoryId ? 0 : -1}
          aria-selected={category.id === activeCategoryId}
          className={`monitor-tab ${category.id === activeCategoryId ? 'active' : ''}`}
          onClick={() => selectCategory(category.id)}
        >
          <span>{category.label}</span>

        </button>
      ))}
    </TabList>
  ), [activeCategoryId, selectCategory])

  const severityEntries = useMemo<{ label: string; severity: string; summary: string }[]>(() => {
    const joinCounts = (parts: string[]) => parts.filter(Boolean).join(', ')
    const readinessSummary = !systemReadiness
      ? 'Readiness status is unavailable.'
      : joinCounts([
          readinessBlockedCount > 0 ? `${readinessBlockedCount} blocked` : '',
          readinessDegradedCount > 0 ? `${readinessDegradedCount} degraded` : '',
          readinessFetchState === 'stale' ? 'stale data' : '',
        ]) || readinessHeaderLabel
    const telemetryCount = telemetryDangerCount + telemetryWarningCount
    const telemetrySummary = telemetryCount > 0
      ? `${joinCounts([
          telemetryDangerCount > 0 ? `${telemetryDangerCount} danger` : '',
          telemetryWarningCount > 0 ? `${telemetryWarningCount} warning` : '',
        ])} telemetry diagnostic${telemetryCount === 1 ? '' : 's'}.`
      : ''
    return [
      { label: 'API', severity: health ? 'healthy' : 'unknown', summary: 'Controller API has not responded yet.' },
      {
        label: 'WebSocket',
        severity: connectionState === 'connected' ? 'healthy' : connectionState === 'disconnected' ? 'danger' : 'warning',
        summary: connectionState === 'disconnected' ? 'Live event stream is disconnected.' : 'Connecting to the live event stream…',
      },
      { label: 'Readiness', severity: readinessHeaderSeverity, summary: readinessSummary },
      {
        label: 'Controller',
        severity: controllerHeaderSeverity,
        summary: controllerHeaderSeverity === 'unknown' ? 'Controller status is unavailable.' : `Controller is reporting "${controllerStatusLabel}".`,
      },
      {
        label: 'Generators',
        severity: generatorHeaderSeverity,
        summary: generators.length === 0 ? 'No generator inventory reported.' : `${generatorIssueCount} of ${generators.length} generator${generators.length === 1 ? '' : 's'} offline.`,
      },
      { label: 'Telemetry', severity: telemetryHeaderSeverity, summary: telemetrySummary },
      {
        label: 'SLA Thresholds',
        severity: thresholdAlertHeaderSeverity,
        summary: incidentStatus.summary,
      },
      {
        label: 'Fleet',
        severity: fleetAlertHeaderSeverity,
        summary: fleetAlertsUnknown && fleetAlertList.length === 0
          ? 'Fleet alert status is unavailable.'
          : generators.length === 0 ? 'No generator inventory reported.' : `${fleetAlertList.length} active fleet alert${fleetAlertList.length === 1 ? '' : 's'}.`,
      },
      {
        label: 'Schedules',
        severity: scheduleHeaderSeverity,
        summary: schedulePresentation.summary,
      },
    ]
  }, [health, connectionState, readinessHeaderSeverity, readinessFetchState, systemReadiness, readinessBlockedCount, readinessDegradedCount, readinessHeaderLabel, controllerHeaderSeverity, controllerStatusLabel, generatorHeaderSeverity, generators, generatorIssueCount, telemetryHeaderSeverity, telemetryDangerCount, telemetryWarningCount, thresholdAlertHeaderSeverity, incidentStatus.summary, fleetAlertHeaderSeverity, fleetAlertList, fleetAlertsUnknown, scheduleHeaderSeverity, schedulePresentation.summary])

  const overallSeverity = useMemo(() => {
    if (severityEntries.some(e => e.severity === 'danger')) return 'danger'
    if (severityEntries.some(e => e.severity === 'warning')) return 'warning'
    if (readinessHeaderSeverity === 'unknown') return 'unknown'
    if (severityEntries.every(e => e.severity === 'unknown')) return 'unknown'
    return 'healthy'
  }, [readinessHeaderSeverity, severityEntries])

  const issueCount = severityEntries.filter(e => e.severity === 'danger' || e.severity === 'warning').length
  const overallLabel = overallSeverity === 'danger'
    ? `${issueCount} issue${issueCount === 1 ? ' needs' : 's need'} attention`
    : overallSeverity === 'warning'
      ? `${issueCount} advisory warning${issueCount === 1 ? '' : 's'}`
      : overallSeverity === 'unknown'
        ? readinessHeaderSeverity === 'unknown'
          ? readinessFetchState === 'loading' && !systemReadiness
            ? 'Waiting for system data…'
            : readinessFetchState === 'error' && !systemReadiness
              ? 'Readiness unavailable'
              : 'Readiness data incomplete'
          : 'Waiting for system data…'
        : 'All systems operational'
  const advisoryEntries = severityEntries.filter(entry => entry.severity === 'danger' || entry.severity === 'warning')
  const advisoryTone: TopbarMetaTone | null = overallSeverity === 'danger'
    ? 'danger'
    : overallSeverity === 'warning'
      ? 'warning'
      : overallSeverity === 'unknown'
        ? 'default'
        : null
  const statusSummaryEntries = overallSeverity === 'unknown'
    ? severityEntries.filter(entry => entry.severity === 'unknown')
    : advisoryEntries
  const advisorySummary = statusSummaryEntries
    .map(entry => `${entry.label}: ${entry.summary || entry.severity}`)
    .join('\n')
  const monitoringTopbarControls = useMemo(() => (
    <div className="monitoring-topbar-controls">
      {monitorCategoryControls}
      {advisoryTone && (
        <button type="button" className={`topbar-meta-chip ${advisoryTone} monitoring-topbar-advisory`} title={advisorySummary} aria-label={`${overallLabel}. View system advisories`} onClick={() => selectCategory('alerts')}>
          {overallLabel}
        </button>
      )}
    </div>
  ), [advisorySummary, advisoryTone, monitorCategoryControls, overallLabel, selectCategory])

  const monitoringTopbarContribution = useMemo(() => ({
    id: 'monitoring-page',
    priority: 10,
    title: activeCategoryId === 'overview' ? 'Monitoring' : activeCategory.label,
    controls: monitoringTopbarControls,
  }), [activeCategory.label, activeCategoryId, monitoringTopbarControls])

  useTopbarContribution(monitoringTopbarContribution)

  useEffect(() => {
    setChildSummaries(prev => {
      let changed = false
      const next: ChildPanelSummaries = { ...prev }
      if (activeCategoryId !== 'telemetry') {
        if (next.runMonitorSources?.status === 'checking') { delete next.runMonitorSources; changed = true }
        if (next.collectors?.loading) { delete next.collectors; changed = true }
        if (next.elkConnections?.loading) { delete next.elkConnections; changed = true }
        if (next.dynatraceConnections?.loading) { delete next.dynatraceConnections; changed = true }
        if (next.prometheusConnections?.loading) { delete next.prometheusConnections; changed = true }
        if (next.platformEvidence?.access === 'loading') { delete next.platformEvidence; changed = true }
      }
      if (activeCategoryId !== 'schedules' && next.timeslots?.loading) {
        delete next.timeslots
        changed = true
      }
      return changed ? next : prev
    })
  }, [activeCategoryId])

  useEffect(() => {
    const pending = pendingJumpCardRef.current
    if (pending) {
      if (pending.categoryId === activeCategoryId) {
        pendingJumpCardRef.current = null
        jumpToCardElement(pending.cardId)
      }
      return
    }
    setSelectedHelpTarget(null)
  }, [activeCategoryId, jumpToCardElement])

  const handleJumpToEntry = useCallback((entry: MonitoringConfiguredEntry) => {
    if (entry.categoryId !== activeCategoryId) {
      selectCategory(entry.categoryId, {
        focusTab: false,
        onProceed: () => {
          pendingJumpCardRef.current = { cardId: entry.cardId, categoryId: entry.categoryId }
          setSelectedHelpTarget({ key: entry.key })
        },
      })
      return
    }
    setSelectedHelpTarget({ key: entry.key })
    jumpToCardElement(entry.cardId)
  }, [activeCategoryId, jumpToCardElement, selectCategory])

  useEffect(() => {
    if (globalObservers !== 'denied') return
    setChildSummaries(prev => {
      if (!prev.platformEvidence) return prev
      const next = { ...prev }
      delete next.platformEvidence
      return next
    })
  }, [globalObservers])

  const railSummaryInput = useMemo<MonitoringConfiguredSummaryInput>(() => ({
    projectId: activeProject?.id,
    projectName: activeProject?.name,
    canManageSystem,
    canManageProjects,
    globalObservers,
    connectionState,
    health,
    inventory,
    readiness: systemReadiness,
    readinessFetchState,
    servicesCount: activeServices.length,
    runningServicesCount: activeServiceCount,
    nativeAnalysisAvailable,
    fleetCapacity,
    fleetAlerts,
    fleetAuditEvents,
    fleetConfiguration,
    restartEnabled: Boolean(restartCapabilities?.enabled),
    apmProfiles,
    monitorPacks,
    telemetryDiagnostics,
    incidentHealth: incidentStatus,
    scheduleHealth,
    scheduleHealthForbidden,
    runCalendar,
    calendarView,
    calendarFilter,
    overallLabel,
    overallAttention: overallSeverity === 'danger' || overallSeverity === 'warning',
    childSummaries,
  }), [
    activeProject?.id,
    activeProject?.name,
    activeServiceCount,
    activeServices.length,
    apmProfiles,
    calendarFilter,
    calendarView,
    canManageProjects,
    canManageSystem,
    childSummaries,
    connectionState,
    fleetAlerts,
    fleetAuditEvents,
    fleetCapacity,
    fleetConfiguration,
    globalObservers,
    health,
    incidentStatus,
    inventory,
    monitorPacks,
    nativeAnalysisAvailable,
    overallLabel,
    overallSeverity,
    readinessFetchState,
    restartCapabilities?.enabled,
    runCalendar,
    scheduleHealth,
    scheduleHealthForbidden,
    systemReadiness,
    telemetryDiagnostics,
  ])

  const calendarDetailsSlot = selectedCalendarEvent ? (
    <div className="settings-companion-card" data-testid="monitoring-calendar-event-details">
      <div className="settings-companion-card-header">
        <div className="settings-companion-card-heading">
          <h3 className="settings-companion-eyebrow">{runCalendarSourceLabel(selectedCalendarEvent)}</h3>
          <strong>{selectedCalendarEvent.title}</strong>
        </div>
        <span className="settings-companion-chip">{formatRunCalendarStatus(selectedCalendarEvent.status, selectedCalendarEvent.reason_code)}</span>
      </div>
      <dl className="settings-help-kv">
        {runCalendarEventMetadataRows(selectedCalendarEvent).slice(1).map(row => (
          <div key={row.label}>
            <dt>{row.label}</dt>
            <dd>{row.value}</dd>
          </div>
        ))}
      </dl>
      <RunCalendarTopologySection event={selectedCalendarEvent} />
      <div className="monitoring-details-actions">
        {selectedCalendarEvent.test_id && onSelectTest && (
          <button type="button" className="btn btn-primary btn-sm" onClick={openSelectedTest}>
            Open test
          </button>
        )}
        <button type="button" className="btn btn-secondary btn-sm" onClick={() => setSelectedCalendarEventId(null)}>
          Clear selection
        </button>
      </div>
    </div>
  ) : undefined

  return (
    <div className="page">
      <div
        className="monitor-readiness-live-summary"
        role="status"
        aria-live="polite"
        aria-atomic="true"
        data-readiness-live-summary
      >
        {readinessLiveAnnouncement}
      </div>
      <ReturnBanner returnTo={returnTo} owner="monitoring" />
      <div className="page-header">
        <div>
          <h2 className="monitor-page-title">
            <span>{activeCategoryId === 'overview' ? 'Monitoring' : activeCategory.label}</span>
            {advisoryTone && (
              <span className={`monitor-title-advisory monitor-header-badge ${advisoryTone}`} title={advisorySummary}>
                {overallLabel}
              </span>
            )}
          </h2>
          <p className="page-subtitle">{MONITOR_CATEGORY_SUBTITLES[activeCategoryId]}</p>
        </div>
      </div>

      {!hasTopbarContributionProvider && monitorCategoryControls}

      <div className={`monitoring-tabbed-layout has-monitoring-right-rail${rightRailCollapsed ? ' right-rail-collapsed' : ''}`}>
        <div ref={monitoringMainCallbackRef} className="monitoring-main">
          <div className="monitor-context-actions settings-inline-actions">
            <span>{activeCategoryId === 'fleet' ? 'Distributed fleet status. Local execution is separate from generator inventory.' : `Project: ${activeProject?.name || 'No project selected'} · Control-plane health is deployment-wide.`}</span>
            {canManageSystem && (activeCategoryId === 'fleet' ? [['pools', 'Configure pools'], ['clusters', 'Connect cluster'], ['cloud', 'Connections & targets'], ['capacity', 'Capacity source'], ['allocations', 'Standing allocations']] : activeCategoryId === 'alerts' ? [['thresholds', 'Alert & stop policies'], ['notifications', 'Notification routes']] : activeCategoryId === 'telemetry' ? [['prometheus', 'APEX platform graphs'], ['grafana', 'Grafana'], ['dashboards', 'Import dashboards']] : activeCategoryId === 'schedules' ? [['scheduling', 'Schedule defaults'], ['allocations', 'Standing allocations']] : [['platform', 'Controller settings'], ['authentication', 'Authentication']]).map(([id, label]) => <a className="related-link" key={id} href={settingsHref(id, currentHash)}>{label}</a>)}
            {activeCategoryId === 'telemetry' && (canManageSystem || canManageProjects) && (
              <>
                <a className="related-link" href={settingsHref('elk-capture', currentHash)}>Elastic capture settings</a>
                <a className="related-link" href={settingsHref('dynatrace-capture', currentHash)}>Dynatrace capture settings</a>
                <a className="related-link" href={settingsHref('prometheus-capture', currentHash)}>Prometheus test monitoring settings</a>
              </>
            )}
            <button
              type="button"
              className="btn btn-secondary btn-sm monitor-refresh-btn"
              data-monitor-help="monitoring.refresh"
              disabled={manualRefreshing}
              onClick={() => void handleManualRefresh()}
            >
              {manualRefreshing ? 'Refreshing…' : 'Refresh'}
            </button>
          </div>
          {activeCategoryId === 'telemetry' && (
            <p className="monitor-context-note">
              APM profiles describe outbound events and trace delivery. Test capture reads external data into an opted-in run.
            </p>
          )}
          {activeCategoryId === 'telemetry' && <MonitoringEvidenceCard canManage={canManageSystem} access={globalObservers} currentHash={currentHash} highlighted={highlightedCardId === 'target-evidence'} onSummaryChange={handlePlatformEvidenceSummary} onOpenHelp={() => openCardHelp('target-evidence')} />}
          {activeCategoryId === 'alerts' && <section className={`monitor-advisories${highlightedCardId === 'monitoring.advisories' ? ' monitor-card-highlighted' : ''}`} data-card-id="monitoring.advisories" aria-label="System advisories" data-monitor-help="monitoring.advisories">
            <h2>System advisories</h2>
            {statusSummaryEntries.length === 0 ? <p>No deployment advisories reported.</p> : statusSummaryEntries.map(entry => <div key={entry.label}>
              <strong>{entry.label}</strong><span>{entry.summary}</span>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => selectCategory(entry.label === 'Generators' || entry.label === 'Fleet' ? 'fleet' : entry.label === 'Telemetry' ? 'telemetry' : entry.label === 'Schedules' ? 'schedules' : 'overview')}>Inspect {entry.label}</button>
            </div>)}
          </section>}
          <div className="monitor-tab-panel" role="tabpanel" aria-label={`${activeCategory.label} monitors`}>
            <div className="monitoring-grid" data-active-category={activeCategory.id}>
            {activeVisibleCards.length === 0 ? (
              <div className="monitor-empty-category">
                No {activeCategory.label} monitors are visible.
              </div>
            ) : activeVisibleCards.map(card => {
              const isFullWidthCard =
                card.id === 'threshold-alerts'
                || (card.id === 'production-readiness' && activeCategoryId === 'alerts')
                || card.id === 'run-monitor-sources'
                || (card.id === 'telemetry-diagnostics' && activeCategoryId === 'telemetry')
                || card.id === 'apm-integrations'
                || card.id === 'monitor-packs'
                || card.id === 'collectors'
                || card.id === 'prometheus-test-connections'
                || card.id === 'fleet-audit'
                || card.id === 'run-calendar'
                || (card.id === 'parquet-analysis' && nativeAnalysisAvailable)
              return (
              <div
                key={card.id}
                data-card-id={card.id}
                className={`monitor-card${isFullWidthCard ? ' monitor-card-full' : ''}${staleCardIds.includes(card.id) ? ' stale' : ''}${highlightedCardId === card.id ? ' monitor-card-highlighted' : ''}`}
              >
                <div className="monitor-header">
                  {card.icon}
                  <span>{card.title}</span>
                  <div className="monitor-header-actions">
                    {staleCardIds.includes(card.id)
                      ? <span className="monitor-header-badge warning" title="The latest refresh for this card failed; previously loaded values may be stale.">Stale</span>
                      : card.headerBadge}
                    <button
                      type="button"
                      className="monitor-card-help-btn"
                      aria-label={`Explain ${card.title}`}
                      data-monitor-help={card.id}
                      onClick={() => openCardHelp(card.id)}
                    >
                      ?
                    </button>
                  </div>
                </div>
                {card.content}
              </div>
              )
            })}
            </div>
          </div>

          {lastRefreshed && (
            <div className="monitor-update-footer" role="status">
              <span className="monitor-last-refreshed">
                Updated available data {lastRefreshed.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: '2-digit' })}
                {staleCardIds.length > 0 ? ` · ${staleCardIds.length} stale card${staleCardIds.length === 1 ? '' : 's'}` : ''}
              </span>
            </div>
          )}

          {restartMessage && (
            <div className="monitor-restart-banner" role="status">
              {restartMessage}
            </div>
          )}
        </div>
        <MonitoringRightRail
          activeCategoryId={activeCategoryId}
          currentHash={currentHash}
          hasDetailsTab={activeCategoryId === 'schedules'}
          detailsSlot={calendarDetailsSlot}
          detailsFocusTrigger={detailsFocusTrigger}
          helpFocusTrigger={helpFocusTrigger}
          selectedHelpTarget={selectedHelpTarget}
          onClearSelection={() => setSelectedHelpTarget(null)}
          onJumpToEntry={handleJumpToEntry}
          collapsed={rightRailCollapsed}
          onToggleCollapsed={toggleRightRailCollapsed}
          summaryInput={railSummaryInput}
        />
      </div>

      {isTelemetryModalOpen && telemetryDiagnostics.length > 0 && (
        <DialogLayer><div className="modal-overlay" {...dialogBackdropProps(() => setIsTelemetryModalOpen(false))}>
          <div ref={telemetryDialogRef} className="modal modal-wide telemetry-modal" role="dialog" aria-modal="true" aria-labelledby="telemetry-diagnostics-title">
            <div className="modal-header telemetry-modal-header">
              <div>
                <h3 id="telemetry-diagnostics-title">Telemetry Diagnostics</h3>
                <p className="page-subtitle">Recent sampled telemetry issues by severity, condition, and affected dependency.</p>
              </div>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setIsTelemetryModalOpen(false)}>Close</button>
            </div>
            <div className="telemetry-modal-summary">
              <div className="telemetry-summary-metric">
                <span className={`telemetry-summary-value ${telemetryDangerCount > 0 ? 'text-danger' : ''}`}>{telemetryDangerCount}</span>
                <span className="telemetry-summary-label">Danger</span>
              </div>
              <div className="telemetry-summary-metric">
                <span className={`telemetry-summary-value ${telemetryWarningCount > 0 ? 'telemetry-text-warning' : ''}`}>{telemetryWarningCount}</span>
                <span className="telemetry-summary-label">Warning</span>
              </div>
              <div className="telemetry-summary-metric">
                <span className="telemetry-summary-value">{telemetryDiagnostics.length}</span>
                <span className="telemetry-summary-label">Total Samples</span>
              </div>
            </div>
            <div className="monitor-body telemetry-modal-body">
              <TelemetryDiagnosticList telemetryDiagnostics={telemetryDiagnostics} />
            </div>
          </div>
        </div></DialogLayer>
      )}

      {isGeneratorsModalOpen && generators.length > 0 && (
        <DialogLayer><div className="modal-overlay" {...dialogBackdropProps(() => setIsGeneratorsModalOpen(false))}>
          <div ref={generatorsDialogRef} className="modal modal-wide telemetry-modal" role="dialog" aria-modal="true" aria-labelledby="generator-inventory-title">
            <div className="modal-header telemetry-modal-header">
              <div>
                <h3 id="generator-inventory-title">Generator Inventory</h3>
                <p className="page-subtitle">Live generator health, capacity, resource usage, and runtime workload.</p>
              </div>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setIsGeneratorsModalOpen(false)}>Close</button>
            </div>
            <div className="telemetry-modal-summary">
              <div className="telemetry-summary-metric">
                <span className={`telemetry-summary-value ${generatorConnectedCount > 0 ? 'text-success' : ''}`}>{generatorConnectedCount}</span>
                <span className="telemetry-summary-label">Online</span>
              </div>
              <div className="telemetry-summary-metric">
                <span className={`telemetry-summary-value ${generatorIssueCount > 0 ? 'telemetry-text-warning' : ''}`}>{generatorIssueCount}</span>
                <span className="telemetry-summary-label">Issues</span>
              </div>
              <div className="telemetry-summary-metric">
                <span className="telemetry-summary-value">{generatorActiveVUsers.toLocaleString()}</span>
                <span className="telemetry-summary-label">Active VUsers</span>
              </div>
            </div>
            {canRestart && (
              <div className="monitor-restart-actions">
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={openGeneratorWorkloadRestart}
                  disabled={!restartCapabilities?.supports.generator_workload}
                >
                  Restart Generator Fleet
                </button>
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={openControllerRestart}
                  disabled={!restartCapabilities?.supports.controller_workload}
                >
                  Restart Controller
                </button>
                {restartMessage && <span className="monitor-action-message">{restartMessage}</span>}
              </div>
            )}
            {/* Restart is a Kubernetes control: a static fleet outside Kubernetes has nothing to say about it. */}
            {canManageSystem && !canRestart && restartDisabledReason && runsOnKubernetes && <p className="monitor-action-message muted">{restartDisabledReason}</p>}
            <div className="monitor-body telemetry-modal-body">
              <GeneratorInventoryList
                generators={generators}
                canRestart={canRestart && Boolean(restartCapabilities?.supports.generator_pod)}
                restartDisabledReason={restartDisabledReason}
                onRestartGenerator={openGeneratorPodRestart}
              />
            </div>
          </div>
        </div></DialogLayer>
      )}

      {restartAction && (
        <ConfirmDestructiveModal
          title={restartAction.title}
          description={restartAction.description}
          target={restartAction.target}
          targetLabel={restartAction.targetLabel}
          confirmLabel={restartAction.confirmLabel}
          allowForce={Boolean(restartCapabilities?.allow_force)}
          forceLabel="Force restart"
          forceDescription={restartAction.forceDescription}
          warning={restartAction.warning}
          error={restartError}
          loading={restartLoading}
          onCancel={() => {
            if (!restartLoading) {
              setRestartAction(null)
              setRestartError(null)
            }
          }}
          onConfirm={submitRestart}
        />
      )}
    </div>
  )
}

function buildConfiguredClusterLabelMap(clusters: ClusterConnection[]): Map<string, string> {
  const counts = new Map<string, number>()
  for (const cluster of clusters) {
    const base = (cluster.name || '').trim() || cluster.id
    counts.set(base, (counts.get(base) ?? 0) + 1)
  }
  return new Map(clusters.map(cluster => {
    const base = (cluster.name || '').trim() || cluster.id
    const label = (counts.get(base) ?? 0) > 1 && base !== cluster.id ? `${base} (${cluster.id})` : base
    return [cluster.id, label]
  }))
}

function buildConfiguredPoolLabelMap(pools: FleetPool[]): Map<string, string> {
  const baseCounts = new Map<string, number>()
  for (const pool of pools) {
    const base = (pool.name || '').trim() || pool.id
    baseCounts.set(base, (baseCounts.get(base) ?? 0) + 1)
  }
  const qualified = pools.map(pool => {
    const base = (pool.name || '').trim() || pool.id
    const qualifier = (pool.region || '').trim() || (pool.cloud_provider || '').trim()
    const needsQualifier = (baseCounts.get(base) ?? 0) > 1
    const candidate = needsQualifier && qualifier && qualifier !== base ? `${base} (${qualifier})` : base
    return { id: pool.id, base, candidate, needsQualifier }
  })
  const qualifiedCounts = new Map<string, number>()
  for (const entry of qualified) {
    qualifiedCounts.set(entry.candidate, (qualifiedCounts.get(entry.candidate) ?? 0) + 1)
  }
  return new Map(qualified.map(entry => {
    const label =
      ((qualifiedCounts.get(entry.candidate) ?? 0) > 1 || (entry.needsQualifier && entry.candidate === entry.base)) &&
      entry.candidate !== entry.id
        ? `${entry.candidate} (${entry.id})`
        : entry.candidate
    return [entry.id, label]
  }))
}

function GeneratorInventoryList({
  generators,
  canRestart,
  restartDisabledReason,
  onRestartGenerator,
}: {
  generators: SystemInventoryResponse['generators']
  canRestart: boolean
  restartDisabledReason?: string
  onRestartGenerator: (generator: SystemInventoryGenerator) => void
}) {
  const idCounts = new Map<string, number>()
  for (const generator of generators) {
    const label = generator.generator_id || generator.target
    idCounts.set(label, (idCounts.get(label) ?? 0) + 1)
  }
  const rows = generators.map(generator => {
    const baseLabel = generator.generator_id || generator.target
    const qualifier =
      generator.pod_name && generator.pod_name !== baseLabel
        ? generator.pod_name
        : generator.target && generator.target !== baseLabel
          ? generator.target
          : ''
    const showQualifier = (idCounts.get(baseLabel) ?? 0) > 1 && Boolean(qualifier)
    const displayKey = showQualifier ? `${baseLabel} (${qualifier})` : baseLabel
    return { generator, baseLabel, qualifier, showQualifier, displayKey }
  })
  const displayCounts = new Map<string, number>()
  for (const row of rows) {
    displayCounts.set(row.displayKey, (displayCounts.get(row.displayKey) ?? 0) + 1)
  }
  return (
    <div className="monitor-inventory-list">
      {rows.map(({ generator, baseLabel, qualifier, showQualifier, displayKey }, index) => {
        const restartLabel =
          (displayCounts.get(displayKey) ?? 0) > 1
            ? generator.target && generator.target !== baseLabel && generator.target !== qualifier
              ? `${displayKey} (${generator.target})`
              : `${displayKey} (${index + 1})`
            : displayKey
        return (
        <div key={`${generator.target || baseLabel}-${index}`} className={`monitor-inventory-item ${generator.status !== 'connected' ? 'is-warning' : ''}`}>
          <div className="monitor-row">
            <span className="monitor-value">
              {baseLabel}
              {showQualifier ? <span className="cell-mono monitor-hint"> · {qualifier}</span> : null}
            </span>
            <span className={`monitor-value ${generator.status === 'connected' ? 'text-success' : 'text-danger'}`}>{generator.status}</span>
          </div>
          {generator.pod_name && (
            <div className="monitor-row">
              <span className="monitor-label">Pod</span>
              <span className="monitor-value cell-mono">{generator.pod_name}</span>
            </div>
          )}
          <div className="monitor-row">
            <span className="monitor-label">Target</span>
            <span className="monitor-value cell-mono">{generator.target}</span>
          </div>
          {generator.region && (
            <div className="monitor-row">
              <span className="monitor-label">Region</span>
              <span className="monitor-value">{generator.region}</span>
            </div>
          )}
          <div className="monitor-row">
            <span className="monitor-label">Available Capacity</span>
            <span className="monitor-value">{(generator.available_capacity ?? 0).toLocaleString()}</span>
          </div>
          {generator.pod_capacity && <div className="monitor-row"><span className="monitor-label">Peak capacity</span><PodCapacityMeter capacity={generator.pod_capacity} /></div>}
          <div className="monitor-row">
            <span className="monitor-label">Active VUsers</span>
            <span className="monitor-value">{(generator.active_vusers ?? 0).toLocaleString()}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">CPU Usage</span>
            <span className="monitor-value">{(generator.cpu_percent ?? 0).toFixed(1)}%</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">CPU Capacity</span>
            <span className="monitor-value">{generator.cpu_limit_cores ? formatCPUCores(generator.cpu_limit_cores) : 'No limit reported'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Memory usage</span>
            <span className="monitor-value">{formatMemoryBytes(generator.memory_bytes)}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Memory Capacity</span>
            <span className="monitor-value">{generator.memory_limit_bytes ? formatMemoryBytes(generator.memory_limit_bytes) : 'No limit reported'}</span>
          </div>
          <div className="monitor-row">
            <span className="monitor-label">Goroutines</span>
            <span className="monitor-value">{(generator.goroutine_count ?? 0).toLocaleString()}</span>
          </div>
          {canRestart && (
          <div className="monitor-action-row">
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              aria-label={`Restart pod ${restartLabel}`}
              onClick={() => onRestartGenerator(generator)}
              disabled={!canRestart || generator.restartable === false}
              title={generator.restartable === false ? generator.restart_blocked_reason : restartDisabledReason}
            >
              Restart Pod
            </button>
            {generator.restart_blocked_reason && <span className="monitor-action-message muted">{generator.restart_blocked_reason}</span>}
          </div>
          )}
        </div>
        )
      })}
    </div>
  )
}

function TelemetryDiagnosticList({ telemetryDiagnostics }: { telemetryDiagnostics: TelemetryDiagnosticEntry[] }) {
  return (
    <div className="telemetry-diagnostic-list">
      {telemetryDiagnostics.map((entry) => (
        <div key={`${entry.test_id}-${entry.timestamp}-${entry.diagnostic.summary}`} className={`telemetry-diagnostic-item ${telemetryDiagnosticSeverityClass(entry.diagnostic.severity)}`}>
          <div className="telemetry-diagnostic-header">
            <span className={`telemetry-diagnostic-badge ${telemetryDiagnosticSeverityClass(entry.diagnostic.severity)}`}>
              {entry.diagnostic.severity}
            </span>
            <span className="telemetry-diagnostic-time">{formatTelemetryDiagnosticTime(entry.timestamp)}</span>
          </div>
          <div className="telemetry-diagnostic-summary">{entry.test_name || entry.test_id}: {entry.diagnostic.summary}</div>
          {entry.diagnostic.conditions?.length ? (
            <div className="telemetry-diagnostic-conditions">{entry.diagnostic.conditions.join(' · ')}</div>
          ) : null}
          {entry.diagnostic.samples?.length ? (
            <div className="telemetry-diagnostic-samples">
              {entry.diagnostic.samples.map((sample) => (
                <div key={`${entry.test_id}-${entry.timestamp}-${sample.issue}-${sample.transaction}`} className="telemetry-diagnostic-sample">
                  <span className="telemetry-diagnostic-sample-issue">{sample.issue}</span>
                  <span className="telemetry-diagnostic-sample-name">{sample.transaction}</span>
                  <span className="telemetry-diagnostic-sample-stats">
                    {sample.issue === 'broker'
                      ? `lag ${Math.round(sample.avg_consumer_lag_ms ?? 0)} ms · msg ${Math.round(sample.avg_message_latency_ms ?? 0)} ms · ${Math.round(sample.avg_messages_sent_per_sec ?? 0)}/${Math.round(sample.avg_messages_received_per_sec ?? 0)} msg/s`
                      : sample.issue === 'dead_letter'
                        ? `${sample.count ?? 0} dead-letter msg${sample.count === 1 ? '' : 's'}`
                      : sample.errors
                        ? `${sample.errors}/${sample.count ?? 0} errors`
                        : `p99 ${Math.round(sample.p99_ms ?? 0)} ms`}
                    {sample.issue !== 'broker' && sample.issue !== 'dead_letter' && sample.avg_ms ? ` · avg ${Math.round(sample.avg_ms)} ms` : ''}
                    {sample.dependency_target ? ` · ${sample.dependency_target}` : ''}
                  </span>
                </div>
              ))}
            </div>
          ) : null}
        </div>
      ))}
    </div>
  )
}

interface MonitorCard {
  id: string
  title: string
  icon: ReactNode
  headerBadge?: ReactNode
  content: ReactNode
}

interface RunCalendarDay {
  key: string
  date: Date
  isOutsidePeriod: boolean
  isToday: boolean
  events: RunCalendarEvent[]
  startingEventCount: number
  continuingEventCount: number
}

export interface RunCalendarModel {
  label: string
  rangeLabel: string
  days: RunCalendarDay[]
}

function InfrastructureReadinessList({ readiness, fetchState }: { readiness: SystemReadinessResponse | null; fetchState: ReadinessFetchState }) {
  const checks = new Map((readiness?.checks ?? []).map(check => [check.name, check]))
  const rows = [
    { id: 'kubernetes', kind: 'kubernetes' as const, check: checks.get('kubernetes_api') },
    { id: 'metadata', kind: 'metadata' as const, check: checks.get('metadata_store') },
    { id: 'cache', kind: 'cache' as const, check: checks.get('cache_backend') },
  ]

  return (
    <ul className="monitor-infrastructure-readiness" aria-label="Infrastructure readiness">
      {rows.map(row => {
        const state = infrastructureReadinessState(row.check, fetchState)
        const latency = readinessDetailNumber(row.check, 'probe_latency_ms')
        const summary = infrastructureReadinessSummary(state, row.check)
        return (
          <li key={row.id} className="monitor-infrastructure-row">
            <div className="monitor-infrastructure-main">
              <span className="monitor-infrastructure-name">{infrastructureReadinessLabel(row.kind, row.check)}</span>
              <span className="monitor-infrastructure-summary">
                {summary}{latency !== null ? ` · ${latency.toLocaleString(undefined, { maximumFractionDigits: 3 })} ms` : ''}
                {fetchState === 'stale' ? ' · Stale data; latest readiness refresh failed.' : ''}
              </span>
            </div>
            <span className={`status-badge monitor-infrastructure-status ${infrastructureReadinessStatusClass(state)}`}>
              {infrastructureReadinessStatusLabel(state)}
            </span>
          </li>
        )
      })}
    </ul>
  )
}

function ActiveServicesList({
  backendServices,
  frontendServices,
  endpointAvailable,
}: {
  backendServices: SystemServicesResponse['services']
  frontendServices: SystemServicesResponse['services']
  endpointAvailable: boolean
}) {
  return (
    <>
      <ServiceGroup title="Backend" services={backendServices} emptyLabel={endpointAvailable ? 'No backend services reported.' : 'Waiting for /api/v1/system/services.'} />
      <ServiceGroup title="Frontend" services={frontendServices} emptyLabel="No dashboard frontend origin detected." />
    </>
  )
}

function ServiceGroup({ title, services, emptyLabel }: { title: string; services: SystemServicesResponse['services']; emptyLabel: string }) {
  const nameCounts = services.reduce<Record<string, number>>((counts, service) => {
    counts[service.name] = (counts[service.name] ?? 0) + 1
    return counts
  }, {})
  return (
    <div className="monitor-service-group">
      <div className="monitor-service-group-title">{title}</div>
      {services.length ? (
        <div className="monitor-service-list">
          {services.map((service, index) => {
            const addressLabel = service.url || service.address || '-'
            const qualifier = addressLabel !== '-' && addressLabel !== service.name ? addressLabel : ''
            const hasDuplicateName = (nameCounts[service.name] ?? 0) > 1 && Boolean(qualifier)
            return (
              <div key={`${service.id}-${index}`} className="monitor-service-row">
                <div className="monitor-service-main">
                  <span className="monitor-service-name">
                    {service.name}
                    {hasDuplicateName ? ` · ${qualifier}` : ''}
                  </span>
                  <span className="monitor-service-address cell-mono">{addressLabel}</span>
                </div>
                <span className={`status-badge monitor-service-status ${serviceStatusClass(service.status)}`}>{service.status}</span>
              </div>
            )
          })}
        </div>
      ) : (
        <p className="monitor-hint">{emptyLabel}</p>
      )}
    </div>
  )
}

function RunCalendarPanel({
  calendar,
  events,
  model,
  view,
  anchor,
  filter,
  capacityReservations,
  showQueued,
  onShowQueuedChange,
  onShowDay,
  selectedEvent,
  showInlineDetails = true,
  canOpenSelectedTest,
  onPrevious,
  onNext,
  onToday,
  onViewChange,
  onFilterChange,
  onSelectEvent,
  onCloseDetails,
  onOpenSelectedTest,
  onScheduleForDate,
}: {
  calendar: RunCalendarResponse | null
  events: RunCalendarEvent[]
  model: RunCalendarModel
  view: RunCalendarView
  anchor: Date
  filter: RunCalendarFilter
  showQueued: boolean
  onShowQueuedChange: (show: boolean) => void
  onShowDay: (date: Date) => void
  capacityReservations?: ReactNode
  selectedEvent: RunCalendarEvent | null
  showInlineDetails?: boolean
  canOpenSelectedTest: boolean
  onPrevious: () => void
  onNext: () => void
  onToday: () => void
  onViewChange: (view: RunCalendarView) => void
  onFilterChange: (filter: RunCalendarFilter) => void
  onSelectEvent: (event: RunCalendarEvent) => void
  onCloseDetails: () => void
  onOpenSelectedTest: () => void
  onScheduleForDate?: (prefillStartLocal: string) => void
}) {
  const [detailCollapsed, setDetailCollapsed] = useState(false)
  // Each event is counted once: runs by where they came from, projected runs
  // as upcoming. Current (queued to stopping) is a part of the runs, said as such.
  const runs = events.filter(event => !event.projected)
  const cronCount = runs.filter(event => event.source === 'cron').length
  const adHocCount = runs.filter(event => event.source === 'ad_hoc').length
  const planCount = runs.filter(event => event.source === 'execution_plan').length
  const currentCount = runs.filter(event => isRunCalendarActiveStatus(event.status)).length
  const projectedCount = events.length - runs.length
  const rangeNotice = formatRunCalendarNotice(calendar)
  const selectedRunId = selectedEvent?.id
  const capacityByDate = useMemo(() => {
    const map = new Map<string, RunCalendarCapacityDay>()
    for (const day of calendar?.capacity?.days ?? []) {
      map.set(day.date, day)
    }
    return map
  }, [calendar])

  useEffect(() => {
    if (selectedRunId) setDetailCollapsed(false)
  }, [selectedRunId])

  return (
    <div className="monitor-body run-calendar-panel">
      <div className="run-calendar-top-row">
        <div className="run-calendar-primary">
          <div className="run-calendar-toolbar">
            <div className="run-calendar-controls">
              <div className="run-calendar-nav" role="group" aria-label="Calendar range">
                <button type="button" className="btn-icon run-calendar-nav-btn" aria-label="Previous range" onClick={onPrevious}>
                  <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                    <path d="m10 12-4-4 4-4" />
                  </svg>
                </button>
                <div className="run-calendar-period-readout" aria-live="polite">
                  <span className="run-calendar-period-label">{model.label}</span>
                  <span className="run-calendar-period-range">{model.rangeLabel}</span>
                </div>
                <button type="button" className="btn-icon run-calendar-nav-btn" aria-label="Next range" onClick={onNext}>
                  <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                    <path d="m6 4 4 4-4 4" />
                  </svg>
                </button>
              </div>
              <button type="button" className="btn btn-secondary btn-sm run-calendar-today-btn" onClick={onToday}>Today</button>
              <div className="run-calendar-segments" role="group" aria-label="Calendar view">
                {(['month', 'week', 'day'] as const).map(option => (
                  <button key={option} type="button" className={view === option ? 'active' : ''} aria-pressed={view === option} onClick={() => onViewChange(option)}>
                    {option.charAt(0).toUpperCase() + option.slice(1)}
                  </button>
                ))}
              </div>
              <div className="run-calendar-segments" role="group" aria-label="Run filter">
                {([
                  ['all', 'All'],
                  ['cron', 'Cron'],
                  ['ad_hoc', 'Ad-hoc'],
                  ['execution_plan', 'Plans'],
                  ['current', 'Current'],
                ] as const).map(([value, label]) => (
                  <button key={value} type="button" className={filter === value ? 'active' : ''} aria-pressed={filter === value} onClick={() => onFilterChange(value)}>
                    {label}
                  </button>
                ))}
              </div>
            </div>
          </div>

          <div className="monitor-calendar-options">
            <span>Display timezone: {Intl.DateTimeFormat().resolvedOptions().timeZone}</span>
            <label className="run-calendar-checkbox"><input type="checkbox" checked={showQueued} onChange={event => onShowQueuedChange(event.target.checked)} /> Show queued runs</label>
            {onScheduleForDate && <button type="button" className="btn btn-primary btn-sm" onClick={() => onScheduleForDate(formatDatetimeLocalValue(new Date(anchor.getFullYear(), anchor.getMonth(), anchor.getDate(), 9)))}>Schedule run</button>}
          </div>
          <p className="monitor-hint">Counts reflect this range and filter. Cron, Ad-hoc and Plans count runs, Upcoming counts runs a schedule or plan will start, and Current (queued to stopping) is part of the runs. Bookings reserve capacity; scheduling a run creates work.</p>
          <div className="run-calendar-summary" aria-label="Run calendar summary">
            <RunCalendarMetric label="Cron" value={cronCount} />
            <RunCalendarMetric label="Ad-hoc" value={adHocCount} />
            <RunCalendarMetric label="Plans" value={planCount} />
            <RunCalendarMetric label="Upcoming" value={projectedCount} />
            <RunCalendarMetric label="Current" value={currentCount} />
          </div>
        </div>
        {capacityReservations && (
          <aside className="run-calendar-reservations-panel" aria-label="Scheduled bookings">
            <div className="run-calendar-reservations-header">
              <span>Scheduled bookings</span>
            </div>
            {capacityReservations}
          </aside>
        )}
      </div>

      {rangeNotice && <div className="run-calendar-notice">{rangeNotice}</div>}

      <div className={`run-calendar-workspace ${showInlineDetails && selectedEvent ? `has-detail ${detailCollapsed ? 'detail-collapsed' : ''}` : ''}`}>
        <div className="run-calendar-main">
          {view === 'day' ? (
            <div className="run-calendar-agenda" aria-label={`Runs for ${formatCalendarDate(anchor)}`}>
              {(model.days[0]?.events.length || 0) === 0 ? (
                <p className="monitor-hint">No runs in this day.</p>
              ) : model.days[0].events.map(event => (
                <RunCalendarEventButton key={event.id} event={event} dayDate={model.days[0].date} selected={selectedEvent?.id === event.id} mode="agenda" onSelect={onSelectEvent} />
              ))}
            </div>
          ) : (
            <div className={`run-calendar-grid ${view}`} aria-label={`${view} run calendar`}>
              {['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'].map(day => (
                <div key={day} className="run-calendar-weekday">{day}</div>
              ))}
              {model.days.map(day => {
                const visibleEvents = day.events.slice(0, view === 'month' ? 4 : 7)
                const hiddenCount = day.events.length - visibleEvents.length
                const capacityDay = capacityByDate.get(day.key)
                const scheduleThisDay = onScheduleForDate
                  ? () => {
                      const slot = new Date(day.date.getFullYear(), day.date.getMonth(), day.date.getDate(), 9, 0, 0, 0)
                      onScheduleForDate(formatDatetimeLocalValue(slot))
                    }
                  : undefined
                return (
                  <div
                    key={day.key}
                    data-calendar-date={day.key}
                    className={`run-calendar-day ${day.isOutsidePeriod ? 'outside' : ''} ${day.isToday ? 'today' : ''} ${scheduleThisDay ? 'schedulable' : ''}`}
                    title={scheduleThisDay ? 'Schedule a run on this day' : undefined}
                  >
                    <div className="run-calendar-day-header">
                      <span className="calendar-day-number">{formatCalendarDayNumber(day.date, view)}</span><time className="calendar-agenda-date" dateTime={day.key}>{day.date.toLocaleDateString(undefined, { weekday: "short", month: "short", day: "numeric" })}</time>
                      <span className="run-calendar-day-header-meta">
                        {scheduleThisDay && (
                          <button type="button" className="btn-icon" aria-label={`Schedule a run on ${day.key}`} onClick={event => { event.stopPropagation(); scheduleThisDay() }}>+</button>
                        )}
                        {capacityDay && capacityDay.reservation_count > 0 && (
                          <span
                            className={`run-calendar-pressure-pip ${capacityDay.pressure}`}
                            title={`Capacity: ${capacityDay.peak_reserved_generators}/${capacityDay.configured_generators} generators reserved (${Math.round(capacityDay.pressure_pct * 100)}%) · ${capacityDay.reservation_count} reservation${capacityDay.reservation_count === 1 ? '' : 's'}`}
                            aria-label={`Capacity pressure ${capacityDay.pressure}`}
                          />
                        )}
                        {day.startingEventCount > 0 && (
                          <span aria-label={`${day.startingEventCount} starting`}>{day.startingEventCount}</span>
                        )}
                        {day.continuingEventCount > 0 && (
                          <span aria-label={`${day.continuingEventCount} continuing`}>↪{day.continuingEventCount}</span>
                        )}
                      </span>
                    </div>
                    <div className="run-calendar-day-events">
                      {visibleEvents.map(event => (
                        <RunCalendarEventButton key={event.id} event={event} dayDate={day.date} selected={selectedEvent?.id === event.id} mode="compact" onSelect={onSelectEvent} />
                      ))}
                      {hiddenCount > 0 && <button type="button" className="run-calendar-more" aria-label={`Show all ${day.events.length} runs on ${day.key}`} onClick={() => onShowDay(day.date)}>+{hiddenCount} more</button>}
                    </div>
                  </div>
                )
              })}
            </div>
          )}
        </div>

        {showInlineDetails && selectedEvent && (
          <aside id="calendar-run-details" className={`run-calendar-detail-panel ${detailCollapsed ? 'collapsed' : ''}`} aria-label="Run details">
            {detailCollapsed ? (
              <PanelToggle className="ux-panel-rail" side="end" expanded={false} panelName="run details" collapsedLabel="Run details" controls="calendar-run-details" onToggle={() => setDetailCollapsed(false)} />
            ) : (
              <div className="run-calendar-detail" role="region" aria-label="Run details">
                <div className="run-calendar-detail-header">
                  <div>
                    <span className={`run-calendar-source ${selectedEvent.source}`}>{runCalendarSourceLabel(selectedEvent)}</span>
                    <h3>{selectedEvent.title}</h3>
                  </div>
                  <div className="run-calendar-detail-icon-actions">
                    <PanelToggle side="end" expanded={true} panelName="run details" collapsedLabel="Run details" controls="calendar-run-details" onToggle={() => setDetailCollapsed(true)} />
                    <button type="button" className="btn-icon" aria-label="Close run details" onClick={onCloseDetails}>
                      <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round">
                        <path d="M4 4l8 8" />
                        <path d="M12 4l-8 8" />
                      </svg>
                    </button>
                  </div>
                </div>
                <div className="run-calendar-detail-grid">
                  {runCalendarEventMetadataRows(selectedEvent).map(row => (
                    <RunCalendarDetailRow key={row.label} label={row.label} value={row.value} />
                  ))}
                </div>
                <RunCalendarTopologySection event={selectedEvent} />
                <div className="run-calendar-detail-actions">
                  <button type="button" className="btn btn-secondary btn-sm" onClick={onCloseDetails}>Close</button>
                  {canOpenSelectedTest && (
                    <button type="button" className="btn btn-primary btn-sm" onClick={onOpenSelectedTest}>Open test</button>
                  )}
                </div>
              </div>
            )}
          </aside>
        )}
      </div>
    </div>
  )
}

function runCalendarEventMetadataRows(event: RunCalendarEvent): Array<{ label: string; value: string }> {
  const rows: Array<{ label: string; value: string }> = [
    { label: 'Status', value: formatRunCalendarStatus(event.status, event.reason_code) },
    { label: 'When', value: `${formatCalendarDateTime(event.start_at, event.timezone)} - ${event.end_at ? formatCalendarDateTime(event.end_at, event.timezone) : 'open'}` },
    { label: 'User', value: runCalendarUserLabel(event) },
    { label: 'Workload', value: `${(event.workload?.total_vusers ?? 0).toLocaleString()} VUsers / ${event.workload?.duration || 'duration pending'}` },
  ]
  if (event.scenario_name || event.scenario_id) {
    rows.push({ label: 'Scenario', value: event.scenario_name || event.scenario_id || '-' })
  }
  if (event.plan_id) {
    rows.push({ label: 'Plan', value: event.plan_name || event.plan_id })
  }
  rows.push({ label: 'Schedule', value: event.schedule_name || event.cron_expr || (event.source === 'ad_hoc' ? 'Ad-hoc' : '-') })
  if (event.cron_expr) {
    rows.push({ label: 'Cron', value: `${event.cron_expr}${event.timezone ? ` / ${event.timezone}` : ''}` })
  }
  if (event.test_ref_key || event.test_id) {
    rows.push({ label: 'Test', value: event.test_ref_key || event.test_id || '-' })
  }
  if (event.reason_code) {
    rows.push({ label: 'Reason', value: formatRunCalendarStatus(event.reason_code) })
  }
  if (event.conflict_summary) {
    rows.push({ label: 'Conflict', value: event.conflict_summary })
  }
  return rows
}

function RunCalendarTopologySection({ event }: { event: RunCalendarEvent }) {
  const topology = event.topology ?? { source: 'unknown', generator_inventory: [], generator_shards: [] }
  const hosts = topology.generator_inventory ?? []
  const hostIdCounts = hosts.reduce<Record<string, number>>((counts, host) => {
    const label = host.generator_id || host.target
    counts[label] = (counts[label] ?? 0) + 1
    return counts
  }, {})
  return (
    <div className="run-calendar-topology">
      <div className="run-calendar-section-heading">
        <span>Controller & Hosts</span>
        <span>{topology.source || 'unknown'}</span>
      </div>
      {topology.controller ? (
        <div className="run-calendar-detail-grid compact">
          <RunCalendarDetailRow label="Controller" value={topology.controller.id || topology.controller.status} />
          <RunCalendarDetailRow label="Address" value={topology.controller.address || '-'} />
        </div>
      ) : (
        <p className="monitor-hint">{topology.summary || 'Controller topology is not captured for this run.'}</p>
      )}
      {topology.generator_shards?.length ? (
        <div className="run-calendar-chip-list">
          {topology.generator_shards.map((shard, index) => (
            <span key={`${shard.group}-${shard.target}-${index}`} className="run-calendar-chip">
              {shard.group || 'group'} / {shard.target || 'auto'} / {shard.vusers.toLocaleString()} VUsers
            </span>
          ))}
        </div>
      ) : null}
      {hosts.length ? (
        <div className="run-calendar-host-list">
          {hosts.slice(0, 4).map((host, index) => {
            const baseLabel = host.generator_id || host.target
            const displayLabel = (hostIdCounts[baseLabel] ?? 0) > 1 && host.target && host.target !== baseLabel
              ? `${baseLabel} (${host.target})`
              : baseLabel
            return (
              <span key={`${host.target || baseLabel}-${index}`} className="run-calendar-host">
                {displayLabel} / {host.status} / {(host.active_vusers ?? 0).toLocaleString()} active
              </span>
            )
          })}
        </div>
      ) : null}
    </div>
  )
}

function RunCalendarMetric({ label, value }: { label: string; value: number }) {
  return (
    <div className="run-calendar-metric">
      <span>{value.toLocaleString()}</span>
      <span>{label}</span>
    </div>
  )
}

function RunCalendarEventButton({ event, dayDate, selected, mode, onSelect }: { event: RunCalendarEvent; dayDate: Date; selected: boolean; mode: 'compact' | 'agenda'; onSelect: (event: RunCalendarEvent) => void }) {
  const continuesIntoDay = runCalendarEventContinuesIntoDay(event, dayDate)
  const scheduledZoneTime = event.timezone ? formatCalendarTime(event.start_at, event.timezone) : ''
  return (
    <button type="button" className={`run-calendar-event ${mode} ${runCalendarEventClass(event)} ${continuesIntoDay ? 'continuing' : ''} ${selected ? 'selected' : ''}`} onClick={() => onSelect(event)} title={`${event.title} / ${continuesIntoDay ? 'continues' : formatRunCalendarStatus(event.status, event.reason_code)}`}>
      <span className="run-calendar-event-time">{event.status === 'queued' ? `Queued since ${formatCalendarDateTime(event.start_at)}` : continuesIntoDay ? '↪ Continues' : formatCalendarTime(event.start_at)}</span>
      <span className="run-calendar-event-title">{event.title}</span>
      <span className="run-calendar-event-meta">{runCalendarSourceLabel(event)} / {formatRunCalendarStatus(event.status, event.reason_code)}{scheduledZoneTime && !continuesIntoDay ? ` / ${scheduledZoneTime}` : ''}</span>
    </button>
  )
}

function RunCalendarDetailRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="run-calendar-detail-row">
      <span>{label}</span>
      <span>{value}</span>
    </div>
  )
}

function getRunCalendarVisibleRange(view: RunCalendarView, anchor: Date) {
  if (view === 'month') {
    const monthStart = new Date(anchor.getFullYear(), anchor.getMonth(), 1)
    const from = startOfWeek(monthStart)
    return { from, to: addDays(from, 42) }
  }
  if (view === 'week') {
    const from = startOfWeek(anchor)
    return { from, to: addDays(from, 7) }
  }
  const from = startOfLocalDay(anchor)
  return { from, to: addDays(from, 1) }
}

export function buildRunCalendarModel(view: RunCalendarView, anchor: Date, events: RunCalendarEvent[]): RunCalendarModel {
  const range = getRunCalendarVisibleRange(view, anchor)
  const dayCount = view === 'month' ? 42 : view === 'week' ? 7 : 1
  const todayKey = localDateKey(new Date())
  const days: RunCalendarDay[] = Array.from({ length: dayCount }, (_, index) => {
    const date = addDays(range.from, index)
    const dayStart = startOfLocalDay(date)
    return {
      key: localDateKey(dayStart),
      date: dayStart,
      isOutsidePeriod: view === 'month' && dayStart.getMonth() !== anchor.getMonth(),
      isToday: localDateKey(dayStart) === todayKey,
      events: [],
      startingEventCount: 0,
      continuingEventCount: 0,
    }
  })
  const daysByKey = new Map(days.map(day => [day.key, day]))
  const rangeStartMs = range.from.getTime()
  const rangeEndMs = range.to.getTime()
  const preparedEvents = events.flatMap(event => {
    const startMs = Date.parse(event.start_at)
    if (!Number.isFinite(startMs)) return []
    const explicitEndMs = event.end_at ? Date.parse(event.end_at) : NaN
    const endMs = Number.isFinite(explicitEndMs) && explicitEndMs > startMs
      ? explicitEndMs
      : startMs + Math.max(parseDurationMs(event.workload?.duration ?? ''), 60_000)
    if (startMs >= rangeEndMs || endMs <= rangeStartMs) return []
    return [{ event, startMs, endMs, startDayKey: localDateKey(new Date(startMs)) }]
  }).sort((left, right) => left.startMs === right.startMs
    ? left.event.title.localeCompare(right.event.title)
    : left.startMs - right.startMs)

  for (const prepared of preparedEvents) {
    let cursor = startOfLocalDay(new Date(Math.max(prepared.startMs, rangeStartMs)))
    while (cursor.getTime() < prepared.endMs && cursor.getTime() < rangeEndMs) {
      const day = daysByKey.get(localDateKey(cursor))
      if (day) {
        day.events.push(prepared.event)
        if (day.key === prepared.startDayKey) day.startingEventCount += 1
        else day.continuingEventCount += 1
      }
      cursor = addDays(cursor, 1)
    }
  }
  return {
    label: formatCalendarModelLabel(view, anchor),
    rangeLabel: `${formatCalendarDate(range.from)} - ${formatCalendarDate(addDays(range.to, -1))}`,
    days,
  }
}

function filterRunCalendarEvents(events: RunCalendarEvent[], filter: RunCalendarFilter) {
  if (filter === 'all') return events
  if (filter === 'current') return events.filter(event => isRunCalendarActiveStatus(event.status))
  return events.filter(event => event.source === filter)
}

function shiftRunCalendarAnchor(anchor: Date, view: RunCalendarView, amount: number) {
  if (view === 'month') {
    return new Date(anchor.getFullYear(), anchor.getMonth() + amount, 1)
  }
  return addDays(anchor, amount * (view === 'week' ? 7 : 1))
}

function runCalendarEventContinuesIntoDay(event: RunCalendarEvent, dayStart: Date) {
  const startMs = new Date(event.start_at).getTime()
  if (!Number.isFinite(startMs)) return false
  return startOfLocalDay(new Date(startMs)).getTime() < startOfLocalDay(dayStart).getTime()
}

function startOfLocalDay(date: Date) {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate())
}

function startOfWeek(date: Date) {
  const start = startOfLocalDay(date)
  start.setDate(start.getDate() - start.getDay())
  return start
}

function addDays(date: Date, days: number) {
  const next = new Date(date)
  next.setDate(next.getDate() + days)
  return next
}

function localDateKey(date: Date) {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
}

function formatCalendarModelLabel(view: RunCalendarView, anchor: Date) {
  if (view === 'month') {
    return anchor.toLocaleDateString([], { month: 'long', year: 'numeric' })
  }
  if (view === 'week') {
    const range = getRunCalendarVisibleRange(view, anchor)
    return `Week of ${formatCalendarDate(range.from)}`
  }
  return anchor.toLocaleDateString([], { weekday: 'long', month: 'long', day: 'numeric', year: 'numeric' })
}

function formatCalendarDate(value: Date | string) {
  const date = typeof value === 'string' ? new Date(value) : value
  if (!Number.isFinite(date.getTime())) return '-'
  return date.toLocaleDateString([], { month: 'short', day: 'numeric', year: 'numeric' })
}

// calendarZoneOptions renders a calendar time in the event's declared timezone
// (with a short zone label) so the displayed time matches when the schedule
// actually fires, instead of silently using the browser's local zone. An empty
// or invalid IANA name falls back to browser-local formatting.
function calendarZoneOptions(timezone?: string): Intl.DateTimeFormatOptions {
  const tz = (timezone || '').trim()
  if (!tz) return {}
  try {
    // Throws RangeError on an unknown IANA zone name.
    new Intl.DateTimeFormat([], { timeZone: tz })
    return { timeZone: tz, timeZoneName: 'short' }
  } catch {
    return {}
  }
}

function formatCalendarDateTime(value: string, timezone?: string) {
  const date = new Date(value)
  if (!Number.isFinite(date.getTime())) return '-'
  return date.toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', ...calendarZoneOptions(timezone) })
}

function formatCalendarTime(value: string, timezone?: string) {
  const date = new Date(value)
  if (!Number.isFinite(date.getTime())) return '-'
  return date.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', ...calendarZoneOptions(timezone) })
}

function formatCalendarDayNumber(date: Date, view: RunCalendarView) {
  if (view === 'month') return String(date.getDate())
  return date.toLocaleDateString([], { month: 'short', day: 'numeric' })
}

function formatRunCalendarStatus(status: string, reason?: string) {
  if (status.toUpperCase() === 'COMPLETE' && reason === 'operator_stopped') return 'Stopped by operator'
  return status
    .replace(/_/g, ' ')
    .toLowerCase()
    .replace(/\b\w/g, letter => letter.toUpperCase())
}

function runCalendarSourceLabel(event: RunCalendarEvent) {
  if (event.source === 'cron') return event.projected ? 'Projected Cron' : 'Cron'
  if (event.source === 'ad_hoc') return 'Ad-hoc'
  if (event.source === 'execution_plan') return event.projected ? 'Projected Plan' : event.test_id ? 'Plan run' : 'Execution Plan'
  return event.source || 'Run'
}

function runCalendarUserLabel(event: RunCalendarEvent) {
  return event.user.display_name || event.user.subject || event.user.owner_display_name || event.user.owner_subject || 'Unknown'
}

function runCalendarEventClass(event: RunCalendarEvent) {
  const source = event.source === 'cron' ? 'cron' : event.source === 'ad_hoc' ? 'ad-hoc' : event.source === 'execution_plan' ? 'execution-plan' : 'other'
  const status = event.status.toLowerCase().replace(/[^a-z0-9]+/g, '-')
  return `${source} ${status} ${event.projected ? 'projected' : ''}`
}

function isRunCalendarActiveStatus(status: string) {
  return ['QUEUED', 'PENDING', 'RESERVED', 'INITIALIZING', 'RUNNING', 'STOPPING', 'PAUSED'].includes(status.toUpperCase())
}

function formatRunCalendarNotice(calendar: RunCalendarResponse | null) {
  if (!calendar) return ''
  const notices: string[] = []
  if (calendar.range?.history_clamped && calendar.range.history_floor) {
    notices.push(`History starts ${formatCalendarDate(calendar.range.history_floor)}`)
  }
  if (calendar.range?.future_clamped && calendar.range.future_ceiling) {
    notices.push(`Future view ends ${formatCalendarDate(calendar.range.future_ceiling)}`)
  }
  if (calendar.truncated) {
    notices.push('Result limit reached')
  }
  return notices.join(' / ')
}

function parseDurationMs(value?: string) {
  if (!value) return 60_000
  const compact = value.trim().toLowerCase()
  const matches = compact.matchAll(/(\d+(?:\.\d+)?)(ms|s|m|h|d)/g)
  let total = 0
  for (const match of matches) {
    const amount = Number(match[1])
    const unit = match[2]
    if (unit === 'ms') total += amount
    if (unit === 's') total += amount * 1000
    if (unit === 'm') total += amount * 60_000
    if (unit === 'h') total += amount * 3_600_000
    if (unit === 'd') total += amount * 86_400_000
  }
  // Free-text durations reach the calendar verbatim (test.DurationStr, scenario.Duration),
  // so a bare number is common; treat it as minutes rather than flooring to one minute.
  if (total === 0 && /^\d+(?:\.\d+)?$/.test(compact)) total = Number(compact) * 60_000
  return total > 0 ? total : 60_000
}

function formatCPUCores(value: number) {
  if (!value) return '0 cores'
  const rounded = Number(value.toFixed(value >= 10 ? 0 : 1))
  return `${rounded} ${rounded === 1 ? 'core' : 'cores'}`
}

function formatMemoryBytes(value: number) {
  if (!value) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let size = value
  let unitIndex = 0
  while (size >= 1024 && unitIndex < units.length - 1) {
    size /= 1024
    unitIndex += 1
  }
  return `${Number(size.toFixed(size >= 10 || unitIndex === 0 ? 0 : 1))} ${units[unitIndex]}`
}

function getCurrentDashboardOrigin(): string {
  if (typeof window === 'undefined') return ''
  const origin = window.location.origin
  return origin && origin !== 'null' ? trimTrailingSlash(origin) : ''
}

export function mergeDashboardService(services: SystemServicesResponse['services'], dashboardOrigin: string): SystemServicesResponse['services'] {
  if (!dashboardOrigin) return services
  const existingDashboard = services.some(service => {
    if (service.id === 'frontend:dashboard') return true
    return service.kind === 'frontend' && service.url
      ? trimTrailingSlash(service.url) === dashboardOrigin
      : false
  })
  if (existingDashboard) return services
  return [
    ...services,
    {
      id: 'frontend:dashboard',
      name: 'Dashboard',
      kind: 'frontend',
      status: 'running',
      address: dashboardOrigin.replace(/^https?:\/\//, ''),
      url: dashboardOrigin,
      source: 'browser_origin',
      metadata: { current_origin: true },
    },
  ]
}

function trimTrailingSlash(value: string): string {
  return value.replace(/\/+$/, '')
}

function isActiveServiceStatus(status: string): boolean {
  const normalized = status.trim().toLowerCase()
  return ['active', 'connected', 'healthy', 'idle', 'ok', 'ready', 'running'].includes(normalized)
}

function serviceStatusClass(status: string): string {
  const normalized = status.trim().toLowerCase()
  if (['running', 'healthy', 'ok', 'connected', 'ready', 'active', 'complete', 'completed', 'passed', 'pass', 'finished'].includes(normalized)) return 'status-running'
  if (['idle', 'paused'].includes(normalized)) return 'status-idle'
  if (['stopping', 'draining', 'degraded', 'cordoned'].includes(normalized)) return 'status-stopping'
  if (['failed', 'unhealthy', 'unreachable', 'unavailable'].includes(normalized)) return 'status-failed'
  return 'status-queued'
}

function mergeOrder(order: string[], ids: string[]) {
  const validIds = new Set(ids)
  const next = order.filter(id => validIds.has(id))
  const retained = new Set(next)
  ids.forEach((id, desiredIndex) => {
    if (retained.has(id)) return
    const followingId = ids.slice(desiredIndex + 1).find(candidate => next.includes(candidate))
    const insertIndex = followingId ? next.indexOf(followingId) : next.length
    next.splice(insertIndex, 0, id)
    retained.add(id)
  })
  return next
}
