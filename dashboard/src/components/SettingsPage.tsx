import AccessNavigation, { type AccessNavigationCounts } from './AccessNavigation'
import { sanitizeReturnToOrigin, sharedAssetsHrefWithReturn } from './sharedAssetsNavigation'
import ReturnBanner from './ux/ReturnBanner'
import ELKConnectionsCard from './ELKConnectionsCard'
import DynatraceConnectionsCard from './DynatraceConnectionsCard'
import PrometheusConnectionsCard from './PrometheusConnectionsCard'
import TabList from './ux/TabList'
import LazyLoadBoundary from './LazyLoadBoundary'
import SettingsConfirmDialog from './SettingsConfirmDialog'
import FormField from './ux/FormField'
import { InfrastructureSetupGuide } from './InfrastructureSetupGuide'
import { CapacityCommitments } from './CapacityCommitments'
import { changedSettingsFields } from './settingsChangeSummary'
import AuditTrailWorkspace, { type AuditTrailFilterForm } from './AuditTrailWorkspace'
import AuditEventDetailsCard from './AuditEventDetailsCard'
import RolesAndPermissionsPanel from './RolesAndPermissionsPanel'
import ConnectionDiagnostics from './ConnectionDiagnostics'
import RedactionPreview from './RedactionPreview'
import NotificationDiagnostics from './NotificationDiagnostics'
import { handleTabKey } from './tabKeyboard'
import { SETTINGS_DESTINATIONS, destinationTitle, settingsDestination, settingsHref, settingsOwner, settingsPageDestination } from './settingsNavigation'
import { destinationForValidationIssue, destinationPersistenceMode, matchesSettingsSearch, settingsSearchControl } from './settingsPageNavigation'
import ComputeInfrastructureCard from './ComputeInfrastructureCard'
import ClustersCard from './ClustersCard'
import FleetPoolsCard from './FleetPoolsCard'
import PoolAllocationCard from './PoolAllocationCard'
import FleetGeneratorsCard from './FleetGeneratorsCard'
import { lazy, Suspense, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { type DashboardThemePreference } from '../hooks/useDashboardTheme'
import { useApplicationApi } from '../hooks/api/useApplicationApi'
import { useRepositoryApi } from '../hooks/api/useRepositoryApi'
import { useApplication } from '../hooks/useApplication'
import { useProject } from '../hooks/useProject'
import type { DeleteEntityResponse } from '../hooks/api/useProjectApi'
import type { ProjectMutation } from '../hooks/projectContext'
import { useApi } from '../hooks/useApi'
import { Application, ApplicationRepository, ArchiveRetentionPlanChangedResponse, ArchiveRetentionPlanResponse, CapacityReservation, DashboardAuditEvent, DashboardAuthAccessResource, DashboardAuthDiagnostics, DashboardAuthDiagnosticsCheck, DashboardAuthEffectiveAccessResource, DashboardAuthRoleDefinition, DashboardAuthStatus, DashboardScriptImportSettings, DashboardServiceAccount, DashboardSystemSettings, Domain, GitHubProjectPolicy, HealthResponse, Project, Release, UsageAccountingResponse, UsageAccountingSnapshot } from '../types'
import { isEffectiveOperationAllowed } from '../utils/authAccessUtils'
import { readStoredString, removeStoredItem, writeStoredJSON, writeStoredString } from '../utils/browserStorage'
import { getErrorMessage } from '../utils/errorUtils'
import {
  CAPACITY_SETTINGS_SUBSECTIONS,
  GENERAL_SETTINGS_SUBSECTIONS,
  GOVERNANCE_SETTINGS_SUBSECTIONS,
  INTEGRATION_SETTINGS_SUBSECTIONS,
  isCapacitySettingsSubsectionId,
  isGovernanceSettingsSubsectionId,
  isIntegrationSettingsSubsectionId,
  isProjectSettingsSubsectionId,
  isSettingsSectionId,
  mergeSettingsOrder,
  PROJECT_SETTINGS_SUBSECTIONS,
  readSettingsSectionArray,
  readSettingsSubsectionId,
  SETTINGS_SECTIONS,
  type CapacitySettingsSubsectionId,
  type GeneralSettingsSubsectionId,
  type GovernanceSettingsSubsectionId,
  type IntegrationSettingsSubsectionId,
  type ProjectSettingsSubsectionId,
  type SettingsSectionId,
} from './settingsSectionLayout'
import { clearSettingsBreadcrumb, readSettingsBreadcrumb, writeSettingsBreadcrumb } from './settingsBreadcrumbs'
import DomainDeploymentTargetCard from './DomainDeploymentTargetCard'
import EntitlementsPanel from './EntitlementsPanel'
import EntitlementHeadroom from './EntitlementHeadroom'
import ProjectPoolQuotasCard, { type ProjectPoolQuotasDraftController } from './ProjectPoolQuotasCard'
import ProjectTelemetryEvidenceCard from './ProjectTelemetryEvidenceCard'
import AnalysisPoliciesPanel from './analysisPolicies/AnalysisPoliciesPanel'
import ProjectAnalysisSettingsPanel from './ProjectAnalysisSettingsPanel'
import { listAllFleetPools } from './fleetCatalogModel'
import {
  formatAuthDiagnosticStatus,
  formatAuthDiagnosticsHeadline,
  formatAuthMode,
  formatAuthScopes,
  formatAuthStatusSummary,
  formatBytes,
  formatDateTime,
  formatDurationSeconds,
  formatHeaderContractValue,
  formatSchedulePolicyLabel,
  formatStatusCounts,
  fromDatetimeLocal,
  normalizeProjectRedactionRules,
  parseAuthScopes,
  parseOptionalNumber,
  sortProjects,
  toDatetimeLocal,
  toDraftRedactionRules,
  type DraftRedactionRule,
} from './settingsPageFormatters'
import {
  applyLiveGeneratorPresetToSettings,
  buildProjectSettingsDraft,
  capacityDraftIssues,
  DEFAULT_SETTINGS,
  deriveEntraIssuer,
  deriveLiveGeneratorPreset,
  describeSettingsSaveError,
  GENERATOR_PRESETS,
  normalizeDashboardSystemSettings,
  OIDC_PROVIDER_PRESETS,
  projectGitHubDraftFromPolicy,
  reservationPoolIssues,
  reservationUsageSummary,
  settingsIssuesBySection,
  settingsIssuesForDestination,
  settingsIssuesForField,
  shiftIndexedRecordOnRemove,
  splitListDraft,
  TELEMETRY_BUDGET_DEFAULTS,
  updateNotificationWebhookDraft,
  validateOptionalPositiveInteger,
  validateProjectDraft,
  validateProjectQuotaField,
  validateSettingsDetailed,
  type SettingsValidationIssue,
  type TelemetryBudgetKey,
} from './settingsPageModel'
import './CreateTestModal.css'
import PhaseLatencyThresholdEditor from './PhaseLatencyThresholdEditor'
import MetricSlaDefaultsEditor from './MetricSlaDefaultsEditor'
import { useMetricSlaCatalog } from './useMetricSlaCatalog'
import type { MetricSLA } from '../types/metricSla'
import { downloadBlob } from '../utils/fileUtils'
import LibraryFederationPanel from './LibraryFederationPanel'
import GitHubIntegrationPanel from './GitHubIntegrationPanel'
import ImportedDashboardsPanel from './ImportedDashboardsPanel'
import PowerBIIntegrationPanel from './PowerBIIntegrationPanel'
import AIAgentIntegrationPanel from './AIAgentIntegrationPanel'
import { notifyAdminSupportStatusChanged } from '../hooks/AdminSupportContext'
import ConfluenceConnectionsCard from './ConfluenceConnectionsCard'
import ConfluenceSystemSettingsCard from './ConfluenceSystemSettingsCard'
import PersonalSettings from './PersonalSettings'
import { isDesktopSurface } from '../desktop/desktopBridge'
import { useTopbarContribution } from '../hooks/TopbarContributionProvider'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { ApiError } from '../hooks/apiClient'
import { useFleetApi } from '../hooks/api/useFleetApi'
import type { FleetPool } from '../types/fleet'
import { reconcileSettingsProjectSnapshots } from './settingsProjectCatalog'
import FeatureAccessPanel, { type FeatureAccessController } from './FeatureAccessPanel'
import type { AccessView } from './accessDestinations'
import { isAccessWorkspaceView, resolveAccessFieldFromEventTarget, type DomainFeaturesSummary } from './accessHelpCatalog'
import AccessRightRail, { ACCESS_RIGHT_RAIL_COLLAPSED_KEY } from './AccessRightRail'
import { type ConfiguredSettingEntry } from './settingsConfiguredSummaryModel'
import { type SelectedSettingTarget } from './settingsHelpCatalog'
import SettingsRightRail from './SettingsRightRail'
import LoadingState from './ux/LoadingState'
import { useSettingFieldSelection } from './useSettingFieldSelection'
import { useSectionListKeys } from './ux/useSectionListKeys'

// Loaded only when a system administrator opens it, to keep it out of the Settings chunk.
const DatabaseBrowserPage = lazy(() => import('./DatabaseBrowserPage'))
const ControllersPage = lazy(() => import('./ControllersPage'))
const RcaMappings = lazy(() => import('./rca/RcaMappings'))
const RcaMetricKinds = lazy(() => import('./rca/RcaMetricKinds'))
const AdminSupportSettingsPanel = lazy(() => import('./AdminSupportSettingsPanel'))

const NOTIFICATION_FORMAT_OPTIONS = [
  { value: 'slack', label: 'Slack Block Kit' },
  { value: 'teams', label: 'Microsoft Teams Adaptive Card' },
  { value: 'dynatrace', label: 'Dynatrace Events API v2' },
  { value: 'grafana', label: 'Grafana annotations' },
  { value: 'cloudevents', label: 'CloudEvents 1.0 (agents and orchestrators)' },
] as const

const NOTIFICATION_EVENTS = [
  'test_created',
  'test_pending',
  'test_started',
  'test_stopping',
  'test_paused',
  'test_resumed',
  'test_failed',
  'test_complete',
  'test_aborted',
  'telemetry_degraded',
  'telemetry_breached',
  'telemetry_recovered',
  'threshold_alert',
  'browser_finding',
  'browser_finding_resolved',
  'telemetry_acceptance',
  'rca_analysis_completed',
  'run_validity',
  'load_phase',
  'fleet_alert',
  'fleet_alert_acknowledged',
  'fleet_alert_unacknowledged',
  'fleet_degraded',
] as const

// Events whose words do not title well by themselves.
const NOTIFICATION_EVENT_LABELS: Partial<Record<typeof NOTIFICATION_EVENTS[number], string>> = {
  rca_analysis_completed: 'Root-cause analysis completed',
  run_validity: 'Run validity suspect or invalid',
}

const NOTIFICATION_EVENT_OPTIONS = NOTIFICATION_EVENTS.map((eventType) => ({
  value: eventType,
  label: NOTIFICATION_EVENT_LABELS[eventType] || eventType
    .split('_')
    .map(part => part ? `${part[0].toUpperCase()}${part.slice(1)}` : '')
    .join(' '),
}))


const SETTINGS_RAIL_GROUPS = [
  'Personal',
  'Workspaces',
  'Test Capture & Publishing',
  'Platform',
  'Alerts & Scheduling',
  'Infrastructure',
  'Connections',
] as const

const DEPLOYMENT_READONLY_RAIL_GROUPS = new Set<string>([
  'Platform',
  'Alerts & Scheduling',
  'Infrastructure',
  'Connections',
])

const TELEMETRY_BUDGET_ROWS: Array<{ key: TelemetryBudgetKey; label: string; desc: string }> = [
  { key: 'max_telemetry_sample_age_ms', label: 'Max Telemetry Sample Age (ms)', desc: 'End-to-end live telemetry budget from collection through controller publish. Always enforced; 0 disables this budget.' },
  { key: 'max_telemetry_generator_lag_ms', label: 'Max Generator Lag (ms)', desc: 'Budget for generator-side capture, aggregation, and serialization. Always enforced; 0 disables this budget.' },
  { key: 'max_telemetry_transport_lag_ms', label: 'Max Transport Lag (ms)', desc: 'Budget for generator-to-controller delivery. Always enforced; 0 disables this budget.' },
  { key: 'max_telemetry_controller_fanout_ms', label: 'Max Controller Fan-out (ms)', desc: 'Budget for controller receipt through websocket publish. Always enforced; 0 disables this budget.' },
  { key: 'max_telemetry_browser_render_lag_ms', label: 'Max Browser Render Lag (ms)', desc: 'Advisory budget for dashboard client receive-to-render delay. It is captured in each run\'s telemetry budget policy (render samples appear in the run\'s stage distributions) but never affects run health or diagnostics; 0 disables it.' },
]

const ALWAYS_VISIBLE_ISSUE_FIELDS = new Set(['capacity_planning.reservations', 'thresholds.phase_latency', 'metric_slas.defaults', 'powerbi.credentials'])
const isIssueAlwaysVisible = (field?: string) => (
  Boolean(field && (ALWAYS_VISIBLE_ISSUE_FIELDS.has(field) || /^capacity_planning\.reservations\.\d+\.pool_id$/.test(field)))
)

const settingsValueAtPath = (root: unknown, path: string): unknown => path.split('.').reduce<unknown>(
  (value, key) => (value && typeof value === 'object' ? (value as Record<string, unknown>)[key] : undefined),
  root,
)

/**
 * Whether an issue's field still holds its saved value: no pending number
 * draft, and the same value as saved. A field that names no stored value (a
 * composite such as schedule_defaults.blackout, or a newly added row) is
 * judged by the nearest stored value above it.
 */
function issueFieldUnedited(field: string, settings: DashboardSystemSettings, saved: DashboardSystemSettings, drafts: Record<string, string>): boolean {
  if (drafts[field] !== undefined) return false
  let path = field
  for (;;) {
    const now = settingsValueAtPath(settings, path)
    const was = settingsValueAtPath(saved, path)
    if (now !== undefined || was !== undefined) return JSON.stringify(now) === JSON.stringify(was)
    const cut = path.lastIndexOf('.')
    if (cut < 0) return true
    path = path.slice(0, cut)
  }
}

function initialTouchedForSettings(settings: DashboardSystemSettings): Record<string, boolean> {
  return Object.fromEntries(
    validateSettingsDetailed(settings)
      .filter(issue => Boolean(issue.field))
      .map(issue => [issue.field!, true]),
  )
}

function settingsDraftFieldValue(settings: DashboardSystemSettings, field: string): string | undefined {
  if (field === 'general.usage_snapshot_interval_seconds') {
    return String(settings.general.usage_snapshot_interval_seconds ?? 0)
  }
  if (field === 'auth.session_max_age_seconds') {
    return String(settings.auth?.session_max_age_seconds ?? 28800)
  }
  if (field === 'auth.graph_sync_interval_seconds') {
    return String(settings.auth?.graph_sync_interval_seconds ?? 1800)
  }
  if (field === 'prometheus.timeout_seconds') {
    return String(settings.prometheus?.timeout_seconds ?? DEFAULT_SETTINGS.prometheus.timeout_seconds)
  }
  if (field === 'opensearch.timeout_seconds') {
    return String(settings.opensearch?.timeout_seconds ?? DEFAULT_SETTINGS.opensearch?.timeout_seconds ?? 10)
  }
  if (field === 'grafana.timeout_seconds') {
    return String(settings.grafana?.timeout_seconds ?? DEFAULT_SETTINGS.grafana?.timeout_seconds ?? 10)
  }
  let value: unknown = settings
  for (const segment of field.split('.')) {
    if (Array.isArray(value)) {
      const index = Number(segment)
      if (!Number.isInteger(index) || index < 0 || index >= value.length) return undefined
      value = value[index]
      continue
    }
    if (value === null || typeof value !== 'object') return undefined
    value = (value as Record<string, unknown>)[segment]
  }
  if (value === undefined || value === null) return undefined
  return String(value)
}

function releaseCatalogRowsMatch(left: Release, right: Release) {
  const keys = new Set([...Object.keys(left), ...Object.keys(right)])
  return Array.from(keys).every(key => Object.is(
    (left as unknown as Record<string, unknown>)[key],
    (right as unknown as Record<string, unknown>)[key],
  ))
}

function releaseCatalogSnapshotCaughtUp(listed: Release, committed: Release) {
  if (releaseCatalogRowsMatch(listed, committed)) return true
  const listedUpdatedAt = Date.parse(listed.updated_at)
  const committedUpdatedAt = Date.parse(committed.updated_at)
  return Number.isFinite(listedUpdatedAt)
    && Number.isFinite(committedUpdatedAt)
    && listedUpdatedAt > committedUpdatedAt
}

function reconcileManagedReleaseSnapshots(
  listed: Release[],
  applicationId: string,
  committedById: Map<string, Release>,
  tombstones: Set<string>,
) {
  const listedIds = new Set<string>()
  const reconciled = listed
    .filter(release => !tombstones.has(release.id))
    .map(release => {
      listedIds.add(release.id)
      const committed = committedById.get(release.id)
      if (!committed) return release
      if (releaseCatalogSnapshotCaughtUp(release, committed)) {
        committedById.delete(release.id)
        return release
      }
      return committed
    })
  committedById.forEach(committed => {
    if (
      committed.application_id === applicationId
      && !tombstones.has(committed.id)
      && !listedIds.has(committed.id)
    ) {
      reconciled.push(committed)
    }
  })
  return reconciled
}

interface SettingsPageProps {
  destinationId?: string
  resourceId?: string
  returnTo?: string
  currentHash?: string
  accessCounts?: AccessNavigationCounts
  onOpenAccessView?: (view: AccessView) => void
  onOpenServiceAccounts?: () => void
  onDestinationChange?: (id: string, focusControl?: string, options?: { preserveDraft?: boolean; replace?: boolean; resourceId?: string | null }) => void
  focusRequest?: { destination: string; control: string } | null
  onFocusHandled?: () => void
  theme: DashboardThemePreference
  onThemeChange: (theme: DashboardThemePreference) => void
  authStatus?: DashboardAuthStatus
  authorityRefreshPending?: boolean
  authorityKey?: string
  onNavigate?: (page: 'access' | 'fleet') => void
  allProjects?: Project[]
  domains?: Domain[]
  activeDomain?: Domain | null
  applicationRepository?: ApplicationRepository | null
  onDomainChange?: (domain: Domain) => void
  onDomainsRefresh?: (
    preferredId?: string,
    reconciliation?: { preserveDomain?: Domain; removeDomainId?: string },
  ) => Promise<Domain[]>
  onProjectUpdate?: (projectID: string, project: ProjectMutation) => Promise<Project>
}

type SettingsSubsectionDefinition<SubsectionId extends string> = {
  id: SubsectionId
  title: string
}


function normalizeArchiveRetentionPlan(plan: ArchiveRetentionPlanResponse): ArchiveRetentionPlanResponse {
  return Array.isArray(plan.candidates) ? plan : { ...plan, candidates: [] }
}

/** The 409 retention_plan_changed body of a refused apply, if that is what failed. */
function retentionPlanChangedPayload(error: unknown): ArchiveRetentionPlanChangedResponse | null {
  if (!(error instanceof ApiError) || error.status !== 409 || error.code !== 'retention_plan_changed') return null
  const payload = error.payload as Partial<ArchiveRetentionPlanChangedResponse> | undefined
  if (!payload?.plan || !payload.plan.summary) return null
  if (payload.plan.candidates !== null && payload.plan.candidates !== undefined && !Array.isArray(payload.plan.candidates)) return null
  return {
    ...(payload as ArchiveRetentionPlanChangedResponse),
    plan: normalizeArchiveRetentionPlan(payload.plan),
  }
}

export default function SettingsPage({
  destinationId,
  resourceId: resourceIdProp,
  returnTo: returnToProp,
  currentHash,
  accessCounts,
  onOpenAccessView,
  onOpenServiceAccounts,
  onDestinationChange,
  focusRequest,
  onFocusHandled,
  theme,
  onThemeChange,
  authStatus,
  authorityRefreshPending = false,
  authorityKey,
  onNavigate,
  allProjects,
  domains = [],
  activeDomain,
  applicationRepository,
  onDomainChange,
  onDomainsRefresh,
  onProjectUpdate,
}: SettingsPageProps) {
  const destination = settingsPageDestination(destinationId)
  const accessSettings = Boolean(destination && settingsOwner(destination.id) === 'access')
  const hasDestinationNavigation = Boolean(onDestinationChange)
  const onDestinationChangeRef = useRef(onDestinationChange)
  onDestinationChangeRef.current = onDestinationChange
  const pendingFocusRedirectRef = useRef<string | null>(null)
  const resourceId = hasDestinationNavigation
    ? (resourceIdProp || '')
    : (resourceIdProp ?? (new URLSearchParams(window.location.hash.split('?')[1] || '').get('resourceId') || ''))
  const requestedReturn = hasDestinationNavigation
    ? (returnToProp || '')
    : (returnToProp ?? (new URLSearchParams(window.location.hash.split('?')[1] || '').get('returnTo') || ''))
  const ownerPage = accessSettings ? 'access' : 'settings'
  const returnTo = sanitizeReturnToOrigin(requestedReturn, ownerPage)
  const [navigationSearch, setNavigationSearch] = useState('')
  const desktopSurface = isDesktopSurface()
  const api = useApi()
  const applicationApi = useApplicationApi()
  const repositoryApi = useRepositoryApi()
  const { runGuarded: queueGuarded, hasDirtyGuard } = useNavigationGuardRunner()
  const {
    applications,
    applicationsLoading,
    applicationsError,
    releases,
    activeApplication,
    activeRelease,
    setActiveApplication,
    setActiveRelease,
    removeApplication,
    removeRelease,
    refreshApplications,
    refreshReleases,
    createAndSelectApplication,
  } = useApplication()
  const {
    projects: scopedProjects,
    projectsError,
    activeProject,
    setActiveProject,
    createAndSelectProject,
    updateProject: updateProjectInContext,
    deleteProject: deleteProjectInContext,
  } = useProject()
  const updateProject = onProjectUpdate || updateProjectInContext
  const [settings, setSettings] = useState<DashboardSystemSettings>(DEFAULT_SETTINGS)
  const [savedSettings, setSavedSettings] = useState<DashboardSystemSettings>(DEFAULT_SETTINGS)
  const [health, setHealth] = useState<HealthResponse | null>(null)
  const [authAccessResources, setAuthAccessResources] = useState<DashboardAuthAccessResource[]>([])
  const [authPolicyLoading, setAuthPolicyLoading] = useState(false)
  const [authPolicyError, setAuthPolicyError] = useState('')
  const authPolicyGenerationRef = useRef(0)
  const [authDiagnostics, setAuthDiagnostics] = useState<DashboardAuthDiagnostics | null>(null)
  const [effectiveAuthAccessResources, setEffectiveAuthAccessResources] = useState<DashboardAuthEffectiveAccessResource[]>([])
  const [loadedEffectiveAuthAccessScope, setLoadedEffectiveAuthAccessScope] = useState<string | null>(null)
  const [authRoles, setAuthRoles] = useState<DashboardAuthRoleDefinition[]>([])
  const [serviceAccounts, setServiceAccounts] = useState<DashboardServiceAccount[]>([])
  const [serviceAccountsLoaded, setServiceAccountsLoaded] = useState(false)
  const [serviceAccountsLoadFailed, setServiceAccountsLoadFailed] = useState(false)
  const [auditEventCount, setAuditEventCount] = useState(0)
  const [auditLoading, setAuditLoading] = useState(false)
  const [auditLoadFailed, setAuditLoadFailed] = useState(false)
  const [auditSettled, setAuditSettled] = useState(false)
  const [selectedAuditEvent, setSelectedAuditEvent] = useState<DashboardAuditEvent | null>(null)
  const [auditDetailsFocusTrigger, setAuditDetailsFocusTrigger] = useState(0)
  const [auditFiltersForRail, setAuditFiltersForRail] = useState<AuditTrailFilterForm | undefined>(undefined)
  const [databaseDetailSlot, setDatabaseDetailSlot] = useState<ReactNode | null>(null)
  const [databaseDetailsFocusTrigger, setDatabaseDetailsFocusTrigger] = useState(0)
  const handleDatabaseDetailSlotChange = useCallback((slot: ReactNode | null) => {
    setDatabaseDetailSlot(slot)
  }, [])
  const handleDatabaseDetailOpen = useCallback(() => {
    setRightRailCollapsed(false)
    writeStoredString('apexload.settings.rightRailCollapsed', 'false')
    setDatabaseDetailsFocusTrigger(count => count + 1)
  }, [])
  const [loading, setLoading] = useState(true)
  const [settingsMutationBusy, setSettingsMutationBusy] = useState(false)
  const [policySaving, setPolicySaving] = useState(false)
  const policySavingRef = useRef(false)
  const [saveMessage, setSaveMessage] = useState('')
  const [requestError, setRequestError] = useState('')
  // Persisted like the subsections below: the whole page subtree is remounted
  // whenever the route hash changes (LazyLoadBoundary is keyed on it), and a
  // domain or project switch rewrites the hash — without persistence every
  // scope switch would bounce the operator back to the General tab.
  const [storedSection, setActiveSection] = useState<SettingsSectionId>(() => readSettingsSubsectionId('apexload.settings.section', 'general', isSettingsSectionId))
  const activeSection = destination?.section ?? storedSection
  const [storedGeneralSubsection, setActiveGeneralSubsection] = useState<GeneralSettingsSubsectionId>(() => readSettingsSubsectionId('apexload.settings.generalSubsection'))
  const [storedGovernanceSubsection, setActiveGovernanceSubsection] = useState<GovernanceSettingsSubsectionId>(() => readSettingsSubsectionId('apexload.settings.governanceSubsection', 'schedule-defaults', isGovernanceSettingsSubsectionId))
  const [storedCapacitySubsection, setActiveCapacitySubsection] = useState<CapacitySettingsSubsectionId>(() => readSettingsSubsectionId('apexload.settings.capacitySubsection', 'availability', isCapacitySettingsSubsectionId))
  const [storedProjectSubsection, setActiveProjectSubsection] = useState<ProjectSettingsSubsectionId>(() => readSettingsSubsectionId('apexload.settings.projectSubsection', 'catalog', isProjectSettingsSubsectionId))
  const [storedIntegrationSubsection, setActiveIntegrationSubsection] = useState<IntegrationSettingsSubsectionId>(() => readSettingsSubsectionId('apexload.settings.integrationSubsection', 'library', isIntegrationSettingsSubsectionId))
  // Derive subsections synchronously when `destination` owns the section so
  // Render 1 never flash-mounts a stale localStorage subsection (e.g. Usage or
  // Entitlements) before the route-sync effect runs.
  const activeGeneralSubsection = (
    destination?.section === 'general' && destination.subsection
      ? destination.subsection
      : storedGeneralSubsection
  ) as GeneralSettingsSubsectionId
  const activeGovernanceSubsection = (
    destination?.governance || storedGovernanceSubsection
  ) as GovernanceSettingsSubsectionId
  const activeCapacitySubsection = (
    destination?.section === 'capacity' && destination.subsection
      ? destination.subsection
      : storedCapacitySubsection
  ) as CapacitySettingsSubsectionId
  const activeProjectSubsection = (
    destination?.section === 'projects' && destination.subsection
      ? destination.subsection
      : storedProjectSubsection
  ) as ProjectSettingsSubsectionId
  const activeIntegrationSubsection = (
    destination?.section === 'integrations' && destination.subsection
      ? destination.subsection
      : storedIntegrationSubsection
  ) as IntegrationSettingsSubsectionId
  const currentDestination = useMemo(() => {
    if (destination) return destination
    const candidates = hasDestinationNavigation
      ? SETTINGS_DESTINATIONS.filter(item => settingsOwner(item.id) === 'settings')
      : SETTINGS_DESTINATIONS
    return candidates.find(item =>
      item.section === activeSection
      && item.scope !== 'browser'
      && !item.resource
      && !item.sharedAssets
      && (!item.subsection || item.subsection === ({
        general: activeGeneralSubsection,
        capacity: activeCapacitySubsection,
        projects: activeProjectSubsection,
        integrations: activeIntegrationSubsection,
      } as Record<string, string>)[activeSection])
      && (!item.governance || item.governance === activeGovernanceSubsection),
    ) || settingsDestination('platform') || candidates[0] || SETTINGS_DESTINATIONS[0]
  }, [
    activeCapacitySubsection,
    activeGeneralSubsection,
    activeGovernanceSubsection,
    activeIntegrationSubsection,
    activeProjectSubsection,
    activeSection,
    destination,
    hasDestinationNavigation,
  ])
  const [readonlyGroupsOpen, setReadonlyGroupsOpen] = useState(() => destination?.scope === 'deployment')
  useEffect(() => {
    setReadonlyGroupsOpen(currentDestination.scope === 'deployment')
  }, [currentDestination.id, currentDestination.scope])
  const [confirmingResetAll, setConfirmingResetAll] = useState(false)
  const [mobileNavOpen, setMobileNavOpen] = useState(false)
  const [rightRailCollapsed, setRightRailCollapsed] = useState(
    () => readStoredString('apexload.settings.rightRailCollapsed') === 'true',
  )
  const [accessRightRailCollapsed, setAccessRightRailCollapsed] = useState(
    () => readStoredString(ACCESS_RIGHT_RAIL_COLLAPSED_KEY) === 'true',
  )
  const [featureAccessSummary, setFeatureAccessSummary] = useState<DomainFeaturesSummary | undefined>(undefined)
  const [selectedFieldTarget, setSelectedFieldTarget] = useState<SelectedSettingTarget | null>(null)
  const lastRequestedJumpRef = useRef<ConfiguredSettingEntry | null>(null)
  useEffect(() => {
    setMobileNavOpen(false)
  }, [currentDestination.id])
  useEffect(() => {
    if (accessSettings) setMobileNavOpen(false)
  }, [accessSettings])
  const fieldIdPrefix = useId()
  const fieldDomId = (field: string) => `${fieldIdPrefix}-${field.replace(/[^a-zA-Z0-9_-]/g, '-')}`
  const fieldDescId = (field: string) => `${fieldDomId(field)}-desc`
  // Raw text for capacity number inputs mid-edit: a blank or non-numeric draft
  // must not snap the stored number to 0, it blocks save with a field error.
  const [capacityFieldDrafts, setCapacityFieldDrafts] = useState<Record<string, string>>({})
  const [touchedFields, setTouchedFields] = useState<Record<string, boolean>>({})
  const [saveAttempted, setSaveAttempted] = useState(false)
  const [loadFailed, setLoadFailed] = useState(false)
  const [saveRecovery, setSaveRecovery] = useState<'' | 'reload'>('')
  // null = fleet API unavailable (pool validation is skipped).
  const [fleetPools, setFleetPools] = useState<FleetPool[] | null>(null)
  const [sectionOrder, setSectionOrder] = useState<SettingsSectionId[]>(() => readSettingsSectionArray('apexload.settings.sectionOrder'))
  const [selectedDomainId, setSelectedDomainId] = useState(activeDomain?.id || domains[0]?.id || '')
  const [newDomainName, setNewDomainName] = useState('')
  const [newDomainDescription, setNewDomainDescription] = useState('')
  const [domainDraftName, setDomainDraftName] = useState('')
  const [domainDraftDescription, setDomainDraftDescription] = useState('')
  const [domainActionError, setDomainActionError] = useState('')
  const [domainDeleteBusy, setDomainDeleteBusy] = useState(false)
  const domainDeleteBusyRef = useRef(false)
  // Creating or deleting a domain switches the workspace scope, which remounts
  // this page; the outcome message and any "the mutation succeeded, do not
  // retry" warning are re-read from breadcrumbs so they survive the remount.
  const [domainActionMessage, setDomainActionMessage] = useState(() =>
    readSettingsBreadcrumb<string>('apexload.settings.domainMessage') || '')
  const [domainReconciliationWarning, setDomainReconciliationWarning] = useState<{
    message: string
    preferredId?: string
    preserveDomain?: Domain
    removeDomainId?: string
  } | null>(() => readSettingsBreadcrumb<{
    message: string
    preferredId?: string
    preserveDomain?: Domain
    removeDomainId?: string
  }>('apexload.settings.domainWarning'))
  const [confirmDeleteDomain, setConfirmDeleteDomain] = useState<Domain | null>(null)
  const [managedReleases, setManagedReleases] = useState(releases)
  const [managedReleasesApplicationId, setManagedReleasesApplicationId] = useState(activeApplication?.id || '')
  const [newApplicationName, setNewApplicationName] = useState('')
  const [newApplicationProjectId, setNewApplicationProjectId] = useState('')
  const [applicationCreateBusy, setApplicationCreateBusy] = useState(false)
  const [newReleaseName, setNewReleaseName] = useState('')
  const [releaseCreateBusy, setReleaseCreateBusy] = useState(false)
  const [applicationActionError, setApplicationActionError] = useState('')
  const [applicationCleanupNotice, setApplicationCleanupNotice] = useState('')
  const [applicationReconciliationWarning, setApplicationReconciliationWarning] = useState<{
    message: string
    scope: 'applications' | 'releases'
    applicationId?: string
  } | null>(null)
  const [renamingApplicationId, setRenamingApplicationId] = useState<string | null>(null)
  const [renamingApplicationName, setRenamingApplicationName] = useState<string | null>(null)
  const [renamingApplicationOriginalName, setRenamingApplicationOriginalName] = useState<string | null>(null)
  const [renamingApplicationUpdatedAt, setRenamingApplicationUpdatedAt] = useState('')
  const [renamingReleaseId, setRenamingReleaseId] = useState<string | null>(null)
  const [renamingReleaseName, setRenamingReleaseName] = useState('')
  const [renamingReleaseOriginalName, setRenamingReleaseOriginalName] = useState<string | null>(null)
  const [renamingReleaseApplicationId, setRenamingReleaseApplicationId] = useState<string | null>(null)
  const [renamingReleaseUpdatedAt, setRenamingReleaseUpdatedAt] = useState('')
  const [confirmDeleteProject, setConfirmDeleteProject] = useState<Project | null>(null)
  const [projectDeleteBusy, setProjectDeleteBusy] = useState(false)
  const projectDeleteBusyRef = useRef(false)
  const [confirmDeleteApp, setConfirmDeleteApp] = useState(false)
  const [confirmDeleteRelease, setConfirmDeleteRelease] = useState<{ id: string; name: string } | null>(null)
  const [confirmArchiveRelease, setConfirmArchiveRelease] = useState<{ id: string; name: string } | null>(null)
  const [confirmApplyRetention, setConfirmApplyRetention] = useState(false)
  const [projects, setProjects] = useState<Project[]>([])
  const installationProjects = allProjects ?? projects
  const settingsNavRef = useSectionListKeys()
  const [selectedProjectId, setSelectedProjectId] = useState('')
  const [newProjectName, setNewProjectName] = useState('')
  const [newProjectDomainId, setNewProjectDomainId] = useState('')
  const [projectDraftName, setProjectDraftName] = useState('')
  const [projectDraftRules, setProjectDraftRules] = useState<DraftRedactionRule[]>([])
  const [projectDraftMaxConcurrentTests, setProjectDraftMaxConcurrentTests] = useState('')
  const [projectDraftMaxVUsers, setProjectDraftMaxVUsers] = useState('')
  const [projectDraftMaxVUsersPerTest, setProjectDraftMaxVUsersPerTest] = useState('')
  const [projectDraftMaxTestDurationMinutes, setProjectDraftMaxTestDurationMinutes] = useState('')
  const [projectDraftGitHubEnabled, setProjectDraftGitHubEnabled] = useState(false)
  const [projectDraftGitHubAllowedRepos, setProjectDraftGitHubAllowedRepos] = useState('')
  const [projectDraftGitHubAllowedBranches, setProjectDraftGitHubAllowedBranches] = useState('')
  const [projectDraftGitHubPathTemplate, setProjectDraftGitHubPathTemplate] = useState('')
  const [projectDraftGitHubRequirePR, setProjectDraftGitHubRequirePR] = useState(true)
  const [projectDraftGitHubAllowDirect, setProjectDraftGitHubAllowDirect] = useState(false)
  const [projectDraftGitHubAllowImport, setProjectDraftGitHubAllowImport] = useState(true)
  const [projectDraftGitHubAllowPush, setProjectDraftGitHubAllowPush] = useState(true)
  const [projectDraftGitHubBulkSync, setProjectDraftGitHubBulkSync] = useState(false)
  const [projectDraftGitHubAutoSync, setProjectDraftGitHubAutoSync] = useState(false)
  const [projectDraftGitHubChecks, setProjectDraftGitHubChecks] = useState(false)
  const [projectDraftGitHubAppInstallation, setProjectDraftGitHubAppInstallation] = useState('')
  const [projectDraftGitHubDefaultRepo, setProjectDraftGitHubDefaultRepo] = useState('')
  const [projectDraftGitHubDefaultBranch, setProjectDraftGitHubDefaultBranch] = useState('')
  const [projectDraftGitHubSyncDirectory, setProjectDraftGitHubSyncDirectory] = useState('')
  const [projectDraftGitHubAutomationIdentity, setProjectDraftGitHubAutomationIdentity] = useState('')
  const [projectActionErrorState, setProjectActionErrorState] = useState<{ message: string; global: boolean }>({ message: '', global: false })
  const projectActionError = projectActionErrorState.message
  const setProjectActionError = useCallback((message: string, global = false) => {
    setProjectActionErrorState({ message, global: Boolean(message) && global })
  }, [])
  const [projectActionMessage, setProjectActionMessage] = useState('')
  const clearProjectActionFeedback = useCallback(() => {
    setProjectActionError('')
    setProjectActionMessage('')
  }, [setProjectActionError])
  // A plan is only meaningful for the saved policy it was computed under: the
  // server's apply re-plans from the current saved settings, so a plan whose
  // policy key no longer matches is treated as cleared.
  const [archiveRetentionPlanEntry, setArchiveRetentionPlanEntry] = useState<{ plan: ArchiveRetentionPlanResponse; policyKey: string } | null>(null)
  const savedArchiveRetentionPolicyKey = useMemo(
    () => JSON.stringify(savedSettings.archive_retention ?? null),
    [savedSettings.archive_retention],
  )
  const archiveRetentionPlanStale = archiveRetentionPlanEntry !== null && archiveRetentionPlanEntry.policyKey !== savedArchiveRetentionPolicyKey
  const archiveRetentionPlan = archiveRetentionPlanEntry && !archiveRetentionPlanStale ? archiveRetentionPlanEntry.plan : null
  // The Apply confirmation re-plans so the count it shows is the one the
  // server is about to act on, not an earlier preview.
  const [applyRetentionCheck, setApplyRetentionCheck] = useState<
    | { status: 'loading' }
    | { status: 'ready'; plan: ArchiveRetentionPlanResponse; policyKey: string; previousCount: number | null }
    | { status: 'error'; message: string }
    | null
  >(null)
  const applyRetentionCheckSeqRef = useRef(0)
  const [archiveRetentionActionError, setArchiveRetentionActionError] = useState('')
  const [archiveRetentionActionMessage, setArchiveRetentionActionMessage] = useState('')
  const [usageAccounting, setUsageAccounting] = useState<UsageAccountingResponse | null>(null)
  const [usageSnapshots, setUsageSnapshots] = useState<UsageAccountingSnapshot[]>([])
  const [usageActionError, setUsageActionError] = useState('')
  const [usageActionMessage, setUsageActionMessage] = useState('')
  const settingsLoadGenerationRef = useRef(0)
  const loadedSettingsStateRef = useRef<{ api: unknown; loadedReadable: boolean; loadedManageable: boolean } | null>(null)
  const settingsMutationBusyRef = useRef(false)
  const applicationCreateBusyRef = useRef(false)
  const releaseCreateBusyRef = useRef(false)
  // True while the application-create project pin was chosen in the select
  // rather than auto-seeded from the workspace: an explicit choice survives
  // clearing the name field, an auto-seed does not.
  const applicationProjectPinExplicitRef = useRef(false)
  const activeApplicationIdRef = useRef(activeApplication?.id)
  const poolQuotaDraftRef = useRef<ProjectPoolQuotasDraftController | null>(null)
  const featureAccessRef = useRef<FeatureAccessController | null>(null)
  const committedManagedReleasesRef = useRef(new Map<string, Release>())
  const managedReleaseTombstonesRef = useRef(new Set<string>())
  const committedProjectsRef = useRef(new Map<string, Project>())
  // Mirrors the catalog cursor so reconciliation can keep a still-valid manual
  // pick instead of snapping back to the first project. A ref, not a dependency:
  // the effect must not re-run on every selection.
  const selectedProjectIdRef = useRef('')
  const projectDraftSourceRef = useRef('')
  const [poolQuotaDraftDirty, setPoolQuotaDraftDirty] = useState(false)
  const [featureAccessDirty, setFeatureAccessDirty] = useState(false)
  activeApplicationIdRef.current = activeApplication?.id

  const commitSettingsProject = useCallback((project: Project) => {
    committedProjectsRef.current.set(project.id, project)
    setProjects(previous => sortProjects([
      ...previous.filter(candidate => candidate.id !== project.id),
      project,
    ]))
  }, [])

  const loadProjectGitHubDraft = useCallback((policy?: GitHubProjectPolicy) => {
    setProjectDraftGitHubEnabled(Boolean(policy?.enabled))
    setProjectDraftGitHubAllowedRepos((policy?.allowed_repos || []).join(', '))
    setProjectDraftGitHubAllowedBranches((policy?.allowed_branches || []).join(', '))
    setProjectDraftGitHubPathTemplate(policy?.path_template || '')
    setProjectDraftGitHubRequirePR(policy?.require_pull_request ?? true)
    setProjectDraftGitHubAllowDirect(Boolean(policy?.allow_direct_commit))
    setProjectDraftGitHubAllowImport(policy?.allow_import ?? true)
    setProjectDraftGitHubAllowPush(policy?.allow_push ?? true)
    setProjectDraftGitHubBulkSync(Boolean(policy?.bulk_sync_enabled))
    setProjectDraftGitHubAutoSync(Boolean(policy?.auto_sync_enabled))
    setProjectDraftGitHubChecks(Boolean(policy?.checks_enabled))
    setProjectDraftGitHubAppInstallation(policy?.app_installation_id ? String(policy.app_installation_id) : '')
    setProjectDraftGitHubDefaultRepo(policy?.default_repo || '')
    setProjectDraftGitHubDefaultBranch(policy?.default_branch || '')
    setProjectDraftGitHubSyncDirectory(policy?.default_sync_directory || '')
    setProjectDraftGitHubAutomationIdentity(policy?.automation_identity || '')
  }, [])

  const buildProjectGitHubDraft = useCallback((existing?: GitHubProjectPolicy): GitHubProjectPolicy => ({
    enabled: projectDraftGitHubEnabled,
    allowed_repos: splitListDraft(projectDraftGitHubAllowedRepos),
    allowed_branches: splitListDraft(projectDraftGitHubAllowedBranches),
    path_template: projectDraftGitHubPathTemplate.trim(),
    require_pull_request: projectDraftGitHubRequirePR,
    allow_direct_commit: projectDraftGitHubAllowDirect,
    allow_import: projectDraftGitHubAllowImport,
    allow_push: projectDraftGitHubAllowPush,
    bulk_sync_enabled: projectDraftGitHubBulkSync,
    auto_sync_enabled: projectDraftGitHubAutoSync,
    checks_enabled: projectDraftGitHubChecks,
    app_installation_id: projectDraftGitHubAppInstallation.trim() ? Number(projectDraftGitHubAppInstallation) : undefined,
    default_repo: projectDraftGitHubDefaultRepo.trim(),
    default_branch: projectDraftGitHubDefaultBranch.trim(),
    default_sync_directory: projectDraftGitHubSyncDirectory.trim(),
    automation_identity: projectDraftGitHubAutomationIdentity.trim(),
    // This form edits source-sync policy only. GitHub Actions authorization is
    // a separate trust boundary and must survive a source-policy save intact.
    actions: existing?.actions,
  }), [
    projectDraftGitHubAllowDirect,
    projectDraftGitHubAllowImport,
    projectDraftGitHubAllowPush,
    projectDraftGitHubAllowedBranches,
    projectDraftGitHubAllowedRepos,
    projectDraftGitHubAppInstallation,
    projectDraftGitHubAutoSync,
    projectDraftGitHubAutomationIdentity,
    projectDraftGitHubBulkSync,
    projectDraftGitHubChecks,
    projectDraftGitHubDefaultBranch,
    projectDraftGitHubDefaultRepo,
    projectDraftGitHubEnabled,
    projectDraftGitHubPathTemplate,
    projectDraftGitHubRequirePR,
    projectDraftGitHubSyncDirectory,
  ])

  const clampSelectedRowBounds = useCallback((nextSettings: DashboardSystemSettings) => {
    setSelectedFieldTarget(prev => {
      if (!prev || prev.rowIndex === undefined) return prev
      if (prev.key.startsWith('notifications.webhooks.') && prev.rowIndex >= nextSettings.notifications.webhooks.length) return null
      if (prev.key.startsWith('capacity_planning.reservations.') && prev.rowIndex >= (nextSettings.capacity_planning.reservations?.length ?? 0)) return null
      if (prev.key === 'thresholds.phase_latency' && prev.rowIndex >= (nextSettings.thresholds.phase_latency?.length ?? 0)) return null
      return prev
    })
  }, [])

  const fleetApi = useFleetApi()
  useLayoutEffect(() => {
    const applicationId = activeApplication?.id || ''
    setManagedReleasesApplicationId(applicationId)
    setManagedReleases([])
    setNewReleaseName('')
    setConfirmDeleteRelease(null)
    setConfirmArchiveRelease(null)
  }, [activeApplication?.id])


  const selectedAccessProject = projects.find(project => project.id === selectedProjectId)
  const effectiveAuthAccessProjectId = selectedAccessProject?.id || activeProject?.id
  const effectiveAuthAccessDomainId = selectedAccessProject?.domain_id || activeProject?.domain_id
  const effectiveAuthAccessScope = [
    effectiveAuthAccessProjectId || '',
    effectiveAuthAccessDomainId || '',
    applicationRepository?.id || '',
    authorityKey || '',
  ].join('\u0000')
  const authorityToken = useMemo(() => authorityKey ? { key: authorityKey } : undefined, [authorityKey])
  const [loadedAuthorityToken, setLoadedAuthorityToken] = useState<typeof authorityToken>()
  const effectiveAuthAccessLoading = loadedEffectiveAuthAccessScope !== effectiveAuthAccessScope
    || loadedAuthorityToken !== authorityToken
  const [authorityAccessError, setAuthorityAccessError] = useState(false)
  const [authorityRetry, setAuthorityRetry] = useState(0)
  const authorityWritesHeld = authorityRefreshPending || Boolean(authorityKey && (effectiveAuthAccessLoading || authorityAccessError))
  const settingsAuthority = useMemo(() => ({ key: authorityKey, held: authorityWritesHeld }), [authorityKey, authorityWritesHeld])
  const liveSettingsAuthority = useRef<typeof settingsAuthority | null>(null)
  useLayoutEffect(() => {
    liveSettingsAuthority.current = settingsAuthority
    return () => {
      liveSettingsAuthority.current = null
    }
  }, [settingsAuthority])
  const canWriteAtThisAuthority = useCallback(
    () => !settingsAuthority.held && liveSettingsAuthority.current === settingsAuthority,
    [settingsAuthority],
  )
  const runGuarded = useCallback<typeof queueGuarded>((proceed, retainedGuardIds) => {
    if (!canWriteAtThisAuthority()) return
    queueGuarded(() => {
      if (canWriteAtThisAuthority()) proceed()
    }, retainedGuardIds)
  }, [canWriteAtThisAuthority, queueGuarded])
  // Mirrored in a ref so the loader below can read the last-loaded scope without
  // taking it as a dependency — depending on it would re-run the effect from its
  // own `finally` and double-fetch on every scope change.
  const loadedEffectiveAuthAccessScopeRef = useRef(loadedEffectiveAuthAccessScope)
  loadedEffectiveAuthAccessScopeRef.current = loadedEffectiveAuthAccessScope

  useEffect(() => {
    let cancelled = false
    // A refresh of the scope we already hold results for keeps those results on
    // failure; a genuine scope change must not show the previous scope's data.
    const shouldPreserveAccessResults = loadedEffectiveAuthAccessScopeRef.current === effectiveAuthAccessScope
    const loadEffectiveAccess = async () => {
      setAuthorityAccessError(false)
      try {
        const response = await api.getAuthEffectiveAccess(effectiveAuthAccessProjectId, {
          domain_id: effectiveAuthAccessDomainId,
          application_repository_id: applicationRepository?.id,
        })
        if (!cancelled) {
          setEffectiveAuthAccessResources(response.resources || [])
          setLoadedEffectiveAuthAccessScope(effectiveAuthAccessScope)
          setLoadedAuthorityToken(authorityToken)
        }
      } catch {
        if (!cancelled) {
          if (!shouldPreserveAccessResults) {
            setEffectiveAuthAccessResources([])
          }
          if (authorityKey) setAuthorityAccessError(true)
          else setLoadedEffectiveAuthAccessScope(effectiveAuthAccessScope)
        }
      }
    }

    loadEffectiveAccess()
    return () => {
      cancelled = true
    }
  }, [
    api,
    applicationRepository?.id,
    authorityKey,
    authorityToken,
    authorityRetry,
    effectiveAuthAccessDomainId,
    effectiveAuthAccessProjectId,
    effectiveAuthAccessScope,
  ])


  const shouldLoadAuthPolicy = !hasDestinationNavigation || currentDestination.id === 'roles'
  const loadAuthPolicy = useCallback(async () => {
    const generation = ++authPolicyGenerationRef.current
    setAuthPolicyLoading(true)
    setAuthPolicyError('')
    try {
      const response = await api.getAuthPolicy()
      if (authPolicyGenerationRef.current === generation) {
        setAuthAccessResources(response.resources || [])
        setAuthRoles(response.roles || [])
      }
    } catch (err) {
      if (authPolicyGenerationRef.current === generation) {
        setAuthAccessResources([])
        setAuthRoles([])
        setAuthPolicyError(err instanceof Error && err.message.trim() ? err.message : 'Unable to load RBAC policy matrix.')
      }
    } finally {
      if (authPolicyGenerationRef.current === generation) {
        setAuthPolicyLoading(false)
      }
    }
  }, [api])

  useEffect(() => {
    if (!shouldLoadAuthPolicy) {
      setAuthPolicyLoading(false)
      return
    }
    void loadAuthPolicy()
    return () => {
      authPolicyGenerationRef.current += 1
    }
  }, [loadAuthPolicy, shouldLoadAuthPolicy])


  const shouldLoadUsage = !hasDestinationNavigation || currentDestination.id === 'usage'
  useEffect(() => {
    if (!shouldLoadUsage) return
    let cancelled = false
    const loadUsage = async () => {
      try {
        const [usageResponse, snapshotResponse] = await Promise.all([
          api.getUsageAccounting(activeProject?.id),
          api.listUsageAccountingSnapshots(activeProject?.id),
        ])
        if (!cancelled) {
          setUsageAccounting(usageResponse)
          setUsageSnapshots(snapshotResponse.snapshots || [])
        }
      } catch {
        if (!cancelled) {
          setUsageAccounting(null)
          setUsageSnapshots([])
        }
      }
    }

    loadUsage()
    return () => {
      cancelled = true
    }
  }, [activeProject?.id, api, shouldLoadUsage])

  useEffect(() => {
    let cancelled = false
    const loadHealth = async () => {
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') {
        return
      }
      try {
        const response = await api.getHealth()
        if (!cancelled) setHealth(response)
      } catch {
        if (!cancelled) setHealth(null)
      }
    }

    loadHealth()
    const interval = setInterval(loadHealth, 5000)

    const handleVisibilityChange = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
        loadHealth()
      }
    }

    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', handleVisibilityChange)
    }

    return () => {
      cancelled = true
      clearInterval(interval)
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', handleVisibilityChange)
      }
    }
  }, [api])

  const validationIssues = useMemo(() => {
    const draftIssues = capacityDraftIssues(capacityFieldDrafts)
    const draftFields = new Set(draftIssues.map(issue => issue.field).filter((field): field is string => Boolean(field)))
    return [
      ...validateSettingsDetailed(settings).filter(issue => !issue.field || !draftFields.has(issue.field)),
      ...draftIssues,
      ...reservationPoolIssues(settings.capacity_planning.reservations, fleetPools),
    ]
  }, [capacityFieldDrafts, fleetPools, settings])
  const validationErrors = useMemo(() => validationIssues.map(issue => issue.message), [validationIssues])
  const issuesBySection = useMemo(() => settingsIssuesBySection(validationIssues), [validationIssues])
  const hasCapacityDraftChanges = useMemo(
    () => Object.entries(capacityFieldDrafts).some(
      ([field, value]) => value !== settingsDraftFieldValue(savedSettings, field),
    ),
    [capacityFieldDrafts, savedSettings],
  )
  const hasUnsavedChanges = useMemo(
    () => JSON.stringify(settings) !== JSON.stringify(savedSettings) || hasCapacityDraftChanges,
    [hasCapacityDraftChanges, settings, savedSettings],
  )
  const authDiagnosticsStale = useMemo(() => JSON.stringify(settings.auth) !== JSON.stringify(savedSettings.auth), [settings.auth, savedSettings.auth])
  const activeAuthMode = authStatus?.mode
  const savedAuthMode = savedSettings.auth.mode
  // Effective-access resources belong to the exact domain/project/repository
  // scope that produced them. While a new scope is loading, fail every
  // capability closed so standalone actions and topbar saves cannot reuse the
  // previous scope's authority even though their fieldsets are already disabled.
  const capabilityAllowed = useCallback((operation: string, defaultWhenMissing = false) => (
    !effectiveAuthAccessLoading
    && !authorityAccessError
    && isEffectiveOperationAllowed(effectiveAuthAccessResources, operation, defaultWhenMissing)
  ), [authorityAccessError, effectiveAuthAccessLoading, effectiveAuthAccessResources])
  const canManageSystem = capabilityAllowed('manage_system')
  const canManageDomains = capabilityAllowed('manage_domains', false)
  const canManageProjects = capabilityAllowed('manage_projects')
  const canManageScripts = capabilityAllowed('manage_scripts')
  const canManageServiceAccounts = capabilityAllowed('manage_service_accounts')
  const canManageUserLifecycle = capabilityAllowed('manage_users')
  const canUseUsers = canManageUserLifecycle || capabilityAllowed('manage_user_bindings')
  const canViewUserActivity = capabilityAllowed('view_user_activity')
  const canViewAudit = capabilityAllowed('view_audit')
  const canReadSystemSettings = !effectiveAuthAccessLoading && (capabilityAllowed('view_system') || canManageSystem)
  const hasReadableSystemSettings = !effectiveAuthAccessLoading && canReadSystemSettings && !loading && !loadFailed
  const authModeRestartPending = Boolean(hasReadableSystemSettings && activeAuthMode && activeAuthMode !== savedAuthMode)
  const canViewSecurityPolicies = !effectiveAuthAccessLoading && (canManageSystem || canManageDomains || canManageProjects)
  const canViewPeopleInNav = canUseUsers || canManageServiceAccounts || canViewUserActivity

  const loadSettings = useCallback(async () => {
    if (authorityWritesHeld || effectiveAuthAccessLoading) return
    const generation = ++settingsLoadGenerationRef.current
    if (!canReadSystemSettings) {
      loadedSettingsStateRef.current = { api, loadedReadable: false, loadedManageable: false }
      setSettings(DEFAULT_SETTINGS)
      setSavedSettings(DEFAULT_SETTINGS)
      clampSelectedRowBounds(DEFAULT_SETTINGS)
      setCapacityFieldDrafts({})
      setTouchedFields({})
      setSaveAttempted(false)
      setRequestError('')
      setSaveRecovery('')
      setLoadFailed(false)
      setLoading(false)
      return
    }
    loadedSettingsStateRef.current = { api, loadedReadable: true, loadedManageable: canManageSystem }
    setLoading(true)
    setRequestError('')
    setSaveRecovery('')
    try {
      const response = normalizeDashboardSystemSettings(await api.getSystemSettings())
      if (generation !== settingsLoadGenerationRef.current) return
      // Inventory-derived capacity remains an explicit operator action. Loading
      // settings must never fabricate a clean persisted baseline from live pods.
      setSettings(response)
      setSavedSettings(response)
      clampSelectedRowBounds(response)
      setCapacityFieldDrafts({})
      setTouchedFields(initialTouchedForSettings(response))
      setSaveAttempted(false)
      setLoadFailed(false)
    } catch (error: unknown) {
      if (generation !== settingsLoadGenerationRef.current) return
      setRequestError(getErrorMessage(error, 'Unable to load system settings'))
      // Keep the form shape intact but disabled (loadFailed gates every
      // fieldset), so fabricated defaults are never editable or fake-clean.
      setSettings(DEFAULT_SETTINGS)
      setSavedSettings(DEFAULT_SETTINGS)
      clampSelectedRowBounds(DEFAULT_SETTINGS)
      setCapacityFieldDrafts({})
      setTouchedFields({})
      setSaveAttempted(false)
      setLoadFailed(true)
    } finally {
      if (generation === settingsLoadGenerationRef.current) setLoading(false)
    }
  }, [api, authorityWritesHeld, canManageSystem, canReadSystemSettings, clampSelectedRowBounds, effectiveAuthAccessLoading])

  useEffect(() => {
    if (authorityWritesHeld || effectiveAuthAccessLoading) return
    const previous = loadedSettingsStateRef.current
    if (
      previous?.api === api
      && previous.loadedReadable === canReadSystemSettings
      && previous.loadedManageable === canManageSystem
    ) {
      return
    }
    void loadSettings()
  }, [api, authorityWritesHeld, canManageSystem, canReadSystemSettings, effectiveAuthAccessLoading, loadSettings])

  useEffect(() => () => {
    settingsLoadGenerationRef.current += 1
  }, [api])

  const prometheusSaved = useMemo(
    () => canManageSystem && JSON.stringify(settings.prometheus) === JSON.stringify(savedSettings.prometheus),
    [canManageSystem, savedSettings.prometheus, settings.prometheus],
  )
  const openSearchSaved = useMemo(
    () => canManageSystem && JSON.stringify(settings.opensearch) === JSON.stringify(savedSettings.opensearch),
    [canManageSystem, savedSettings.opensearch, settings.opensearch],
  )
  const grafanaSaved = useMemo(
    () => canManageSystem && JSON.stringify(settings.grafana) === JSON.stringify(savedSettings.grafana),
    [canManageSystem, savedSettings.grafana, settings.grafana],
  )
  const notificationsSaved = useMemo(
    () => canManageSystem && JSON.stringify(settings.notifications) === JSON.stringify(savedSettings.notifications),
    [canManageSystem, savedSettings.notifications, settings.notifications],
  )
  const retentionDirty = useMemo(
    () =>
      JSON.stringify(settings.archive_retention) !== JSON.stringify(savedSettings.archive_retention)
      || Object.entries(capacityFieldDrafts).some(
        ([field, value]) => field.startsWith('archive_retention.') && value !== settingsDraftFieldValue(savedSettings, field),
      ),
    [capacityFieldDrafts, savedSettings, settings.archive_retention],
  )

  // Global, admin-only resources load only for callers who may read them;
  // a project admin on a policy page otherwise collects a 403 for each.
  useEffect(() => {
    if (!canManageSystem) return
    let cancelled = false
    listAllFleetPools(fleetApi.listFleetPools)
      .then(nextPools => {
        if (!cancelled) setFleetPools(nextPools)
      })
      .catch(() => {
        if (!cancelled) setFleetPools(null)
      })
    return () => {
      cancelled = true
    }
  }, [canManageSystem, fleetApi])

  const shouldLoadAuthDiagnostics = canManageSystem && (!hasDestinationNavigation || currentDestination.id === 'authentication')
  useEffect(() => {
  if (!shouldLoadAuthDiagnostics) return
  let cancelled = false
  const loadAuthDiagnostics = async () => {
    try {
      const response = await api.getAuthDiagnostics()
      if (!cancelled) {
        setAuthDiagnostics(response)
      }
    } catch {
      if (!cancelled) {
        setAuthDiagnostics(null)
      }
    }
  }

  loadAuthDiagnostics()
  return () => {
    cancelled = true
  }
  }, [api, shouldLoadAuthDiagnostics])

  const shouldLoadServiceAccounts = canManageServiceAccounts && (!hasDestinationNavigation || currentDestination.id === 'roles')
  useEffect(() => {
    if (!shouldLoadServiceAccounts) return
    let cancelled = false
    setServiceAccountsLoaded(false)
    setServiceAccountsLoadFailed(false)
    const loadServiceAccounts = async () => {
      try {
        const response = await api.listAuthServiceAccounts()
        if (!cancelled) {
          setServiceAccounts(response.service_accounts || [])
          setServiceAccountsLoaded(true)
          setServiceAccountsLoadFailed(false)
        }
      } catch {
        if (!cancelled) {
          setServiceAccounts([])
          setServiceAccountsLoaded(false)
          setServiceAccountsLoadFailed(true)
        }
      }
    }

    loadServiceAccounts()
    return () => {
      cancelled = true
    }
  }, [api, shouldLoadServiceAccounts])

  const canSave = (
    validationErrors.length === 0
    && !loading
    && !loadFailed
    && !settingsMutationBusy
    && hasUnsavedChanges
    && canManageSystem
    && !settings.notifications.webhooks.some(webhook => webhook.url_redacted)
  )
  const formDisabled = loading || loadFailed || settingsMutationBusy || effectiveAuthAccessLoading || !canManageSystem
  const markFieldsTouched = (...fields: string[]) => {
    setTouchedFields(prev => {
      if (fields.every(field => prev[field])) return prev
      const next = { ...prev }
      fields.forEach(field => {
        next[field] = true
      })
      return next
    })
  }
  // The monitored-metric catalogue is read through a project route (system settings has none of
  // its own); any project the admin can see lists the same packs.
  const metricSlaCatalog = useMetricSlaCatalog(activeSection === 'metric-slas' ? (selectedProjectId || projects[0]?.id) : undefined)
  const savedMetricSlaIds = useMemo(() => new Set((savedSettings.metric_slas?.defaults ?? []).map(sla => sla.id).filter(Boolean)), [savedSettings.metric_slas])
  const fieldAccessibility = (field: string, descId?: string, ...companionFields: string[]) => {
    const showIssues = Boolean(isIssueAlwaysVisible(field) || touchedFields[field] || saveAttempted)
    const invalid = showIssues && settingsIssuesForField(validationIssues, field).length > 0
    return {
      'aria-invalid': invalid ? (true as const) : undefined,
      'aria-describedby': invalid ? `settings-issue-${field}` : descId,
      onBlur: () => markFieldsTouched(field, ...companionFields),
    } as const
  }
  const renderFieldIssues = (field: string) => {
    if (!isIssueAlwaysVisible(field) && !touchedFields[field] && !saveAttempted) return null
    const issues = settingsIssuesForField(validationIssues, field)
    return issues.length ? <div id={`settings-issue-${field}`} role="alert">{issues.map(message => <p key={message} className="settings-error-inline settings-field-error">{message}</p>)}</div> : null
  }
  const selectedDomain = useMemo(
    () => domains.find(domain => domain.id === selectedDomainId) || domains.find(domain => domain.id === activeDomain?.id) || domains[0] || null,
    [activeDomain?.id, domains, selectedDomainId],
  )
  const projectCountByDomain = useMemo(() => {
    const counts = new Map<string, number>()
    projects.forEach(project => {
      const domainID = project.domain_id || 'default'
      counts.set(domainID, (counts.get(domainID) || 0) + 1)
    })
    return counts
  }, [projects])
  const selectedDomainProjectCount = selectedDomain ? projectCountByDomain.get(selectedDomain.id) || 0 : 0
  // Read-out of the workspace scope every catalog on this page is filtered by.
  // It reflects the global Domain > Project > Application selection rather than
  // offering a second, competing set of pickers.
  // activeDomain leads, not the page-local selection: App derives the scoped
  // ProjectContext from activeDomain, so that is what the catalogs below are
  // actually filtered by. Reading the local selection first would let the
  // breadcrumb claim a domain the data does not belong to.
  const scopeBreadcrumb = useMemo(
    () => [
      activeDomain?.name || selectedDomain?.name || '',
      activeProject?.name || '',
      activeApplication?.name || '',
    ].filter(Boolean),
    [activeApplication?.name, activeDomain?.name, activeProject?.name, selectedDomain?.name],
  )
  const domainDraftValidationError = selectedDomain && !domainDraftName.trim() ? 'Domain name is required.' : ''
  const domainHasUnsavedChanges = Boolean(
    selectedDomain
    && (
      domainDraftName.trim() !== selectedDomain.name
      || domainDraftDescription.trim() !== (selectedDomain.description || '')
    ),
  )
  const selectedProject = useMemo(
    () => projects.find(project => project.id === selectedProjectId) || null,
    [projects, selectedProjectId],
  )
  selectedProjectIdRef.current = selectedProjectId
  // Where a create row would file its new record: the project pinned when the
  // draft started, otherwise the workspace project. The id can outlive the
  // catalog entry when a draft is guarded across a domain switch, so both rows
  // fall back to the raw id rather than claiming there is no target.
  const applicationCreateProjectId = newApplicationProjectId || activeProject?.id || ''
  // The settings catalog can retain committed projects from other domains (a
  // deliberate reconciliation bridge). Creating an application must only offer
  // this domain's projects, or an "empty" domain would present a create row
  // that silently files the application into another domain.
  const applicationCreateProjects = useMemo(() => {
    const domainId = activeDomain?.id || 'default'
    return projects.filter(project => (project.domain_id || 'default') === domainId)
  }, [activeDomain?.id, projects])
  const projectDraftValidationError = useMemo(
    () => {
      if (!selectedProject) return ''
      return (
        validateProjectDraft(projectDraftName, projectDraftRules) ||
        validateProjectQuotaField('Project max concurrent tests', projectDraftMaxConcurrentTests) ||
        validateProjectQuotaField('Project max VUsers', projectDraftMaxVUsers) ||
        validateProjectQuotaField('Project max VUsers per test', projectDraftMaxVUsersPerTest) ||
        validateProjectQuotaField('Project max test duration (minutes)', projectDraftMaxTestDurationMinutes) ||
        validateOptionalPositiveInteger('GitHub App installation ID', projectDraftGitHubAppInstallation)
      )
    },
    [projectDraftGitHubAppInstallation, projectDraftMaxConcurrentTests, projectDraftMaxVUsers, projectDraftMaxVUsersPerTest, projectDraftMaxTestDurationMinutes, projectDraftName, projectDraftRules, selectedProject],
  )
  const projectChangedFields = useMemo(() => {
    if (!selectedProject) {
      return []
    }

    const current = {
      name: selectedProject.name,
      settings: buildProjectSettingsDraft(
        toDraftRedactionRules(selectedProject.settings?.redaction_rules),
        selectedProject.settings?.max_concurrent_tests !== undefined ? String(selectedProject.settings.max_concurrent_tests) : '',
        selectedProject.settings?.max_vusers !== undefined ? String(selectedProject.settings.max_vusers) : '',
        selectedProject.settings?.max_vusers_per_test !== undefined ? String(selectedProject.settings.max_vusers_per_test) : '',
        selectedProject.settings?.max_test_duration_minutes !== undefined ? String(selectedProject.settings.max_test_duration_minutes) : '',
        projectGitHubDraftFromPolicy(selectedProject.settings?.github),
        selectedProject.settings?.pool_quotas,
		selectedProject.settings?.features,
      ),
    }
    const draft = {
      name: projectDraftName.trim(),
		settings: buildProjectSettingsDraft(projectDraftRules, projectDraftMaxConcurrentTests, projectDraftMaxVUsers, projectDraftMaxVUsersPerTest, projectDraftMaxTestDurationMinutes, buildProjectGitHubDraft(selectedProject?.settings?.github), selectedProject?.settings?.pool_quotas, selectedProject?.settings?.features),
    }

    return changedSettingsFields(current, draft)
  }, [
    buildProjectGitHubDraft,
    projectDraftMaxConcurrentTests,
    projectDraftMaxTestDurationMinutes,
    projectDraftMaxVUsers,
    projectDraftMaxVUsersPerTest,
    projectDraftName,
    projectDraftRules,
    selectedProject,
  ])
  const projectHasUnsavedChanges = projectChangedFields.length > 0
  const customRuleCount = useMemo(
    () => normalizeProjectRedactionRules(projectDraftRules).length,
    [projectDraftRules],
  )
  const availabilitySnapshot = health?.capacity_availability
  const notificationWebhookCount = settings.notifications.webhooks.length
  const availabilitySourceLabel = availabilitySnapshot?.source === 'configured_plus_live'
    ? availabilitySnapshot.live_available_generators !== undefined
      ? 'Live snapshot + configured ceiling'
      : 'Configured ceiling only'
    : 'Configured inventory only'
  const auditQueryEnabled = canViewAudit && (!hasDestinationNavigation || currentDestination.id === 'audit')
  const formatAuditSummary = useCallback((unit?: string): string => {
    if (effectiveAuthAccessLoading) return 'Loading…'
    if (!canViewAudit) return 'Restricted'
    if (auditLoading || (auditQueryEnabled && !auditSettled)) return 'Loading…'
    if (auditLoadFailed) return 'Unavailable'
    if (!auditSettled) return 'Open to load'
    return unit ? `${auditEventCount} ${unit}${auditEventCount === 1 ? '' : 's'}` : String(auditEventCount)
  }, [auditEventCount, auditLoadFailed, auditLoading, auditQueryEnabled, auditSettled, canViewAudit, effectiveAuthAccessLoading])
  const generalSubsectionSummaries = useMemo<Record<GeneralSettingsSubsectionId, string>>(() => ({
    platform: `${settings.general.max_concurrent_tests} tests`,
    usage: usageAccounting ? `${usageAccounting.totals.run_count} runs` : 'No usage yet',
    entitlements: 'Edition & limits',
    authentication: formatAuthMode(settings.auth.mode),
    governance: formatAuditSummary('audit event'),
  }), [formatAuditSummary, settings.auth.mode, settings.general.max_concurrent_tests, usageAccounting])
  const governanceSubsectionSummaries = useMemo<Record<GovernanceSettingsSubsectionId, string>>(() => ({
    'schedule-defaults': formatSchedulePolicyLabel(settings.schedule_defaults.approval_policy || 'auto'),
    'script-imports': settings.script_imports.allow_source_secret_migration ? 'Migration enabled' : 'Migration disabled',
    'service-account-apis': serviceAccountsLoadFailed ? 'Unavailable' : `${serviceAccounts.length} account${serviceAccounts.length === 1 ? '' : 's'}`,
    'recent-audit-events': formatAuditSummary('event'),
  }), [formatAuditSummary, serviceAccounts.length, serviceAccountsLoadFailed, settings.schedule_defaults.approval_policy, settings.script_imports.allow_source_secret_migration])
  const capacitySubsectionSummaries = useMemo<Record<CapacitySettingsSubsectionId, string>>(() => ({
    availability: `${availabilitySnapshot?.effective_available_generators ?? settings.capacity_planning.availability.configured_available_generators} available`,
    generator: `${settings.capacity_planning.generator.cpu_cores} CPU / ${settings.capacity_planning.generator.memory_mb} MB`,
    reservations: `${settings.capacity_planning.reservations?.length ?? 0} allocations`,
    retention: settings.archive_retention.enabled ? `${settings.archive_retention.default_retention_days} days` : 'Disabled',
  }), [
    availabilitySnapshot?.effective_available_generators,
    settings.archive_retention.default_retention_days,
    settings.archive_retention.enabled,
    settings.capacity_planning.availability.configured_available_generators,
    settings.capacity_planning.generator.cpu_cores,
    settings.capacity_planning.generator.memory_mb,
    settings.capacity_planning.reservations?.length,
  ])
  const capacityIssueBadges = useMemo(() => {
    const counts: Partial<Record<CapacitySettingsSubsectionId, number>> = {}
    ;(issuesBySection.capacity ?? []).forEach(issue => {
      if (!issue.subsection || !isCapacitySettingsSubsectionId(issue.subsection)) return
      counts[issue.subsection] = (counts[issue.subsection] ?? 0) + 1
    })
    return counts
  }, [issuesBySection])
  const reservationUsage = useMemo(() => reservationUsageSummary(settings), [settings])
  const projectSubsectionSummaries = useMemo<Record<ProjectSettingsSubsectionId, string>>(() => ({
    catalog: `${projects.length} project${projects.length === 1 ? '' : 's'}`,
    limits: selectedProject ? selectedProject.name : 'Select project',
    github: projectDraftGitHubEnabled ? 'Enabled' : 'Disabled',
    analysis: selectedProject?.settings?.analysis?.revision ? `Revision ${selectedProject.settings.analysis.revision}` : 'Not set',
    redaction: `${customRuleCount} rule${customRuleCount === 1 ? '' : 's'}`,
    'analysis-policies': selectedProject ? selectedProject.name : 'Select project',
    'rca-mappings': selectedProject ? selectedProject.name : 'Select project',
  }), [customRuleCount, projectDraftGitHubEnabled, projects.length, selectedProject])
  const integrationSubsectionSummaries = useMemo<Record<IntegrationSettingsSubsectionId, string>>(() => ({
    'elk-capture': activeProject?.name || 'Project scoped',
    'dynatrace-capture': activeProject?.name || 'Project scoped',
    'prometheus-capture': activeProject?.name || 'Project scoped',
    library: activeProject?.name || 'Project scoped',
    github: settings.github.enabled ? 'Enabled' : 'Disabled',
    prometheus: settings.prometheus.enabled ? 'Enabled' : 'Disabled',
    opensearch: settings.opensearch?.enabled ? 'Enabled' : 'Disabled',
    grafana: settings.grafana?.enabled ? 'Enabled' : 'Disabled',
    dashboards: 'Grafana import',
    powerbi: settings.powerbi?.enabled ? 'Enabled' : 'Disabled',
    confluence: activeProject?.name || 'Project scoped',
    'ai-agent': settings.ai_agent?.enabled ? 'Enabled' : 'Disabled',
    notifications: `${notificationWebhookCount} webhook${notificationWebhookCount === 1 ? '' : 's'}`,
    'admin-support': settings.admin_support?.enabled ? 'Enabled' : 'Disabled',
  }), [activeProject?.name, notificationWebhookCount, settings.github.enabled, settings.prometheus.enabled, settings.powerbi?.enabled, settings.ai_agent?.enabled, settings.admin_support?.enabled, settings.opensearch?.enabled, settings.grafana?.enabled])

  useEffect(() => {
    setSectionOrder(prev => mergeSettingsOrder(prev))
  }, [])

  useEffect(() => {
    if (destination) {
      pendingFocusRedirectRef.current = null
      if (destination.scope === 'browser') return
      setActiveSection(destination.section)
      if (destination.section === 'general') setActiveGeneralSubsection(destination.subsection as GeneralSettingsSubsectionId || 'platform')
      if (destination.governance) setActiveGovernanceSubsection(destination.governance as GovernanceSettingsSubsectionId)
      if (destination.section === 'capacity' && destination.subsection) setActiveCapacitySubsection(destination.subsection as CapacitySettingsSubsectionId)
      if (destination.section === 'projects') setActiveProjectSubsection(destination.subsection as ProjectSettingsSubsectionId || 'catalog')
      if (destination.section === 'integrations') setActiveIntegrationSubsection(destination.subsection as IntegrationSettingsSubsectionId || 'library')
      return
    }
    if (pendingFocusRedirectRef.current && hasDestinationNavigation) {
      return
    }
    const targetSection = readStoredString('apexload.settings.focusSection') as SettingsSectionId | ''
    const validTargetSection = Boolean(targetSection && SETTINGS_SECTIONS.some(section => section.id === targetSection))
    if (targetSection) {
      removeStoredItem('apexload.settings.focusSection')
    }
    const targetSubsection = validTargetSection ? readStoredString('apexload.settings.focusSubsection') : ''
    if (readStoredString('apexload.settings.focusSubsection')) {
      removeStoredItem('apexload.settings.focusSubsection')
    }
    if (!validTargetSection) {
      if (hasDestinationNavigation && (!destinationId || !settingsDestination(destinationId))) {
        if (effectiveAuthAccessLoading) return
        const hasStoredSection = Boolean(readStoredString('apexload.settings.section'))
        const roleDefaultId = canManageSystem
          ? 'platform'
          : canManageProjects
            ? 'projects'
            : canManageDomains
              ? 'domains'
              : 'preferences'
        const roleFallback = settingsDestination(roleDefaultId) || SETTINGS_DESTINATIONS[0]
        const canKeepCurrent =
          hasStoredSection
          && (canManageSystem || currentDestination.scope !== 'deployment')
          && (canManageSystem || canManageDomains || currentDestination.id !== 'domains')
          && settingsOwner(currentDestination.id) === 'settings'
        const canonical = canKeepCurrent
          ? (SETTINGS_DESTINATIONS.find(
              item => settingsOwner(item.id) === 'settings' && item.id === currentDestination.id,
            ) || roleFallback)
          : roleFallback
        pendingFocusRedirectRef.current = canonical.id
        onDestinationChangeRef.current?.(canonical.id, undefined, { preserveDraft: true, replace: true })
      }
      return
    }
    if (hasDestinationNavigation) {
      const defaultSubsection = ({
        general: 'platform',
        capacity: 'availability',
        projects: 'catalog',
        integrations: 'library',
      } as Partial<Record<SettingsSectionId, string>>)[targetSection as SettingsSectionId]
      const resolvedSubsection = targetSubsection || defaultSubsection
      const targetDest = SETTINGS_DESTINATIONS.find(
        item =>
          !item.resource
          && !item.sharedAssets
          && item.scope !== 'browser'
          && item.section === targetSection
          && (!resolvedSubsection || item.subsection === resolvedSubsection),
      ) || SETTINGS_DESTINATIONS.find(
        item => !item.resource && !item.sharedAssets && item.scope !== 'browser' && item.section === targetSection,
      )
      if (targetDest) {
        pendingFocusRedirectRef.current = targetDest.id
        onDestinationChangeRef.current?.(targetDest.id, undefined, { preserveDraft: true, replace: true })
        return
      }
    }
    setActiveSection(targetSection as SettingsSectionId)
    if (targetSubsection) {
      if (targetSection === 'capacity' && isCapacitySettingsSubsectionId(targetSubsection)) {
        setActiveCapacitySubsection(targetSubsection)
      }
    }
    window.setTimeout(() => {
      document.getElementById(`settings-section-${targetSection}`)?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
    }, 150)
  }, [
    canManageDomains,
    canManageProjects,
    canManageSystem,
    currentDestination.id,
    currentDestination.scope,
    destination,
    destinationId,
    effectiveAuthAccessLoading,
    hasDestinationNavigation,
  ])

  useEffect(() => {
    let cancelled = false
    const loadManagedReleases = async () => {
      if (!activeApplication?.id) {
        setManagedReleases([])
        return
      }
      try {
        const response = await applicationApi.listReleases(activeApplication.id, true)
        if (!cancelled) {
          setManagedReleasesApplicationId(activeApplication.id)
          setManagedReleases(reconcileManagedReleaseSnapshots(
            response.releases || [],
            activeApplication.id,
            committedManagedReleasesRef.current,
            managedReleaseTombstonesRef.current,
          ))
        }
      } catch {
        if (!cancelled) {
          setManagedReleasesApplicationId(activeApplication.id)
          setManagedReleases(reconcileManagedReleaseSnapshots(
            releases,
            activeApplication.id,
            committedManagedReleasesRef.current,
            managedReleaseTombstonesRef.current,
          ))
        }
      }
    }
    loadManagedReleases()
    return () => {
      cancelled = true
    }
  }, [activeApplication?.id, applicationApi, releases])

  const visibleManagedReleases = managedReleasesApplicationId === (activeApplication?.id || '')
    ? managedReleases
    : []

  // Settings reads the project catalog from ProjectContext rather than fetching
  // its own. App re-provides that context already filtered to the active domain,
  // so the catalog here follows the domain picker instead of listing every
  // project in the installation.
  useEffect(() => {
    const nextProjects = reconcileSettingsProjectSnapshots(
      scopedProjects || [],
      committedProjectsRef.current,
    )
    const nextSelected = nextProjects.find(project => project.id === activeProject?.id)
      || nextProjects.find(project => project.id === selectedProjectIdRef.current)
      || nextProjects[0]
      || null
    setProjects(nextProjects)
    const draftSource = JSON.stringify(nextSelected)
    if (authStatus?.provider === 'entra' && projectDraftSourceRef.current === draftSource &&
        selectedProjectIdRef.current === (nextSelected?.id || '')) return
    projectDraftSourceRef.current = draftSource
    setSelectedProjectId(nextSelected?.id || '')
    setProjectDraftName(nextSelected?.name || '')
    setProjectDraftRules(toDraftRedactionRules(nextSelected?.settings?.redaction_rules))
    setProjectDraftMaxConcurrentTests(nextSelected?.settings?.max_concurrent_tests !== undefined ? String(nextSelected.settings.max_concurrent_tests) : '')
    setProjectDraftMaxVUsers(nextSelected?.settings?.max_vusers !== undefined ? String(nextSelected.settings.max_vusers) : '')
    setProjectDraftMaxVUsersPerTest(nextSelected?.settings?.max_vusers_per_test !== undefined ? String(nextSelected.settings.max_vusers_per_test) : '')
    setProjectDraftMaxTestDurationMinutes(nextSelected?.settings?.max_test_duration_minutes !== undefined ? String(nextSelected.settings.max_test_duration_minutes) : '')
    loadProjectGitHubDraft(nextSelected?.settings?.github)
  }, [activeProject?.id, authStatus?.provider, loadProjectGitHubDraft, scopedProjects])

  // The provider owns loading errors now that Settings no longer fetches.
  useEffect(() => {
    if (projectsError) {
      setProjectActionError(projectsError)
    }
  }, [projectsError, setProjectActionError])

  useEffect(() => {
    if (domains.length === 0) {
      setSelectedDomainId('')
      return
    }
    setSelectedDomainId(prev => {
      if (activeDomain?.id && domains.some(domain => domain.id === activeDomain.id)) {
        return activeDomain.id
      }
      if (prev && domains.some(domain => domain.id === prev)) {
        return prev
      }
      return domains[0].id
    })
  }, [activeDomain?.id, domains])

  useEffect(() => {
    setDomainDraftName(selectedDomain?.name || '')
    setDomainDraftDescription(selectedDomain?.description || '')
  }, [selectedDomain?.description, selectedDomain?.id, selectedDomain?.name])

  useEffect(() => {
    writeStoredJSON('apexload.settings.sectionOrder', sectionOrder)
  }, [sectionOrder])

  const persistNavigationSelection = !accessSettings
    && !effectiveAuthAccessLoading
    && !(hasDestinationNavigation && !destination)
    && currentDestination.scope !== 'browser'

  useEffect(() => {
    if (!persistNavigationSelection) return
    writeStoredJSON('apexload.settings.section', activeSection)
  }, [activeSection, persistNavigationSelection])

  useEffect(() => {
    if (!persistNavigationSelection) return
    writeStoredJSON('apexload.settings.generalSubsection', activeGeneralSubsection)
  }, [activeGeneralSubsection, persistNavigationSelection])

  useEffect(() => {
    if (!persistNavigationSelection) return
    writeStoredJSON('apexload.settings.governanceSubsection', activeGovernanceSubsection)
  }, [activeGovernanceSubsection, persistNavigationSelection])

  useEffect(() => {
    if (!persistNavigationSelection) return
    writeStoredJSON('apexload.settings.capacitySubsection', activeCapacitySubsection)
  }, [activeCapacitySubsection, persistNavigationSelection])

  useEffect(() => {
    if (!persistNavigationSelection) return
    writeStoredJSON('apexload.settings.projectSubsection', activeProjectSubsection)
  }, [activeProjectSubsection, persistNavigationSelection])

  useEffect(() => {
    if (!persistNavigationSelection) return
    writeStoredJSON('apexload.settings.integrationSubsection', activeIntegrationSubsection)
  }, [activeIntegrationSubsection, persistNavigationSelection])

  const updateGeneral = (key: keyof DashboardSystemSettings['general'], value: string) => {
    setSettings((prev) => ({
      ...prev,
      general: {
        ...prev.general,
        [key]: key === 'api_endpoint' ? value : Math.max(0, Number(value) || 0),
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateGeneralNumeric = (
    key: 'max_concurrent_tests' | 'metrics_interval_seconds' | 'usage_snapshot_interval_seconds',
    value: string,
  ) => {
    updateCapacityDraftNumber(`general.${key}`, value, parsed => {
      setSettings((prev) => ({
        ...prev,
        general: { ...prev.general, [key]: parsed },
      }))
    })
  }

  const updateClientApp = (availability: DashboardSystemSettings['client_app']['availability']) => {
    setSettings((prev) => ({
      ...prev,
      client_app: {
        ...prev.client_app,
        availability,
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateClientDownloads = (enabled: boolean) => {
    setSettings((prev) => ({
      ...prev,
      client_downloads: {
        ...prev.client_downloads,
        enabled,
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const updatePhaseLatencyRules = (rules: NonNullable<DashboardSystemSettings['thresholds']['phase_latency']>) => {
    setSettings((prev) => ({
      ...prev,
      thresholds: { ...prev.thresholds, phase_latency: rules.length ? rules : undefined },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const removePhaseLatencyRule = (index: number) => {
    setTouchedFields(prev => shiftIndexedRecordOnRemove(prev, 'thresholds.phase_latency.', index))
    setSettings((prev) => {
      const next = (prev.thresholds.phase_latency ?? []).filter((_, i) => i !== index)
      return {
        ...prev,
        thresholds: { ...prev.thresholds, phase_latency: next.length ? next : undefined },
      }
    })
    setSaveMessage('')
    setRequestError('')
  }

  const updateMetricSlaDefaults = (defaults: MetricSLA[]) => {
    setSettings(prev => ({ ...prev, metric_slas: { defaults } }))
    setSaveMessage('')
    setRequestError('')
  }

  const removeMetricSlaDefault = (index: number) => {
    setTouchedFields(prev => shiftIndexedRecordOnRemove(prev, 'metric_slas.defaults.', index))
    setSettings(prev => ({ ...prev, metric_slas: { defaults: (prev.metric_slas?.defaults ?? []).filter((_, i) => i !== index) } }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateThreshold = (key: keyof DashboardSystemSettings['thresholds'], value: string) => {
    setSettings((prev) => ({
      ...prev,
      thresholds: {
        ...prev.thresholds,
        [key]: parseOptionalNumber(value),
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  // Capacity number inputs are draft-backed: the raw text is always recorded so
  // the input shows what the admin typed, and the settings number only changes
  // when the draft parses. Blank drafts surface as required-field errors via
  // capacityDraftIssues instead of writing 0. Out-of-range numbers are written
  // unclamped so validation reports them rather than silently mutating input.
  const updateCapacityDraftNumber = (field: string, value: string, apply: (parsed: number) => void) => {
    setCapacityFieldDrafts(prev => ({ ...prev, [field]: value }))
    const parsed = parseOptionalNumber(value)
    if (parsed !== undefined) {
      apply(parsed)
    }
    setSaveMessage('')
    setRequestError('')
  }

  const updateCapacityPlanning = (
    key: keyof DashboardSystemSettings['capacity_planning'],
    value: string,
  ) => {
    if (key !== 'headroom_pct') return
    updateCapacityDraftNumber('capacity_planning.headroom_pct', value, parsed => {
      setSettings(prev => ({
        ...prev,
        capacity_planning: { ...prev.capacity_planning, headroom_pct: parsed },
      }))
    })
  }

  const updateGenerator = (key: keyof DashboardSystemSettings['capacity_planning']['generator'], value: string) => {
    updateCapacityDraftNumber(`capacity_planning.generator.${key}`, value, parsed => {
      setSettings(prev => ({
        ...prev,
        capacity_planning: {
          ...prev.capacity_planning,
          generator: { ...prev.capacity_planning.generator, [key]: parsed },
        },
      }))
    })
  }

  const updateAvailability = (key: keyof DashboardSystemSettings['capacity_planning']['availability'], value: string) => {
    if (key === 'source') {
      setSettings(prev => ({
        ...prev,
        capacity_planning: {
          ...prev.capacity_planning,
          availability: { ...prev.capacity_planning.availability, source: value as DashboardSystemSettings['capacity_planning']['availability']['source'] },
        },
      }))
      setSaveMessage('')
      setRequestError('')
      return
    }
    updateCapacityDraftNumber(`capacity_planning.availability.${key}`, value, parsed => {
      setSettings(prev => ({
        ...prev,
        capacity_planning: {
          ...prev.capacity_planning,
          availability: { ...prev.capacity_planning.availability, [key]: parsed },
        },
      }))
    })
  }

  const updateScheduleDefaults = (key: keyof DashboardSystemSettings['schedule_defaults'], value: string) => {
    setSettings((prev) => ({
      ...prev,
      schedule_defaults: {
        ...prev.schedule_defaults,
        [key]: value,
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateScriptImports = (patch: Partial<DashboardScriptImportSettings>) => {
    setSettings(prev => ({
      ...prev,
      script_imports: {
        ...prev.script_imports,
        ...patch,
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const clearCapacityDraftPrefix = (prefix: string) => {
    setCapacityFieldDrafts(prev => Object.fromEntries(
      Object.entries(prev).filter(([field]) => !field.startsWith(prefix)),
    ))
  }

  const addReservation = () => {
    setSettings((prev) => ({
      ...prev,
      capacity_planning: {
        ...prev.capacity_planning,
        reservations: [...(prev.capacity_planning.reservations ?? []), { project_id: '', reserved_generators: 1 }],
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateReservation = (index: number, patch: Partial<CapacityReservation>) => {
    setSettings((prev) => {
      const reservations = [...(prev.capacity_planning.reservations ?? [])]
      const existing = reservations[index]
      if (!existing) return prev
      const next: CapacityReservation = { ...existing, ...patch }
      // Empty datetime inputs clear the window bound entirely.
      if (patch.starts_at === '') delete next.starts_at
      if (patch.ends_at === '') delete next.ends_at
      // The "Global envelope" pool option clears the pool scope entirely.
      if (patch.pool_id === '') delete next.pool_id
      reservations[index] = next
      return { ...prev, capacity_planning: { ...prev.capacity_planning, reservations } }
    })
    setSaveMessage('')
    setRequestError('')
  }

  const reconcileSelectedRowRemoval = (prefix: string, removedIndex: number) => {
    setSelectedFieldTarget(prev => {
      if (!prev || !prev.key.startsWith(prefix) || prev.rowIndex === undefined) return prev
      if (prev.rowIndex === removedIndex) return null
      if (prev.rowIndex > removedIndex) return { ...prev, rowIndex: prev.rowIndex - 1 }
      return prev
    })
  }

  const removeReservation = (index: number) => {
    setSettings((prev) => ({
      ...prev,
      capacity_planning: {
        ...prev.capacity_planning,
        reservations: (prev.capacity_planning.reservations ?? []).filter((_, i) => i !== index),
      },
    }))
    setCapacityFieldDrafts(prev => shiftIndexedRecordOnRemove(prev, 'capacity_planning.reservations.', index))
    setTouchedFields(prev => shiftIndexedRecordOnRemove(prev, 'capacity_planning.reservations.', index))
    reconcileSelectedRowRemoval('capacity_planning.reservations.', index)
    setSaveMessage('')
    setRequestError('')
  }

  const updateArchiveRetention = (key: keyof DashboardSystemSettings['archive_retention'], value: boolean | string) => {
    if (key === 'enabled') {
      setSettings((prev) => ({
        ...prev,
        archive_retention: { ...prev.archive_retention, enabled: Boolean(value) },
      }))
    } else if (key === 'default_retention_days' || key === 'har_retention_days' || key === 'device_evidence_retention_days') {
      const field = `archive_retention.${key}`
      updateCapacityDraftNumber(field, String(value), parsed => {
        setSettings(prev => ({
          ...prev,
          archive_retention: { ...prev.archive_retention, [key]: parsed },
        }))
      })
    } else if (key === 'har_artifact_dir') {
      setSettings(prev => ({
        ...prev,
        archive_retention: { ...prev.archive_retention, har_artifact_dir: String(value) },
      }))
    }
    setArchiveRetentionActionMessage('')
    setArchiveRetentionActionError('')
    setSaveMessage('')
    setRequestError('')
  }

  const planArchiveRetention = async () => {
    if (!canManageSystem) {
      setArchiveRetentionActionError('Current session cannot manage archive retention.')
      setArchiveRetentionActionMessage('')
      return
    }
    const policyKey = savedArchiveRetentionPolicyKey
    try {
      const plan = normalizeArchiveRetentionPlan(await api.planArchiveRetention())
      setArchiveRetentionPlanEntry({ plan, policyKey })
      setArchiveRetentionActionMessage(`Retention plan found ${plan.summary.candidate_count} prune candidate${plan.summary.candidate_count === 1 ? '' : 's'}.`)
      setArchiveRetentionActionError('')
    } catch (error: unknown) {
      setArchiveRetentionActionError(getErrorMessage(error, 'Unable to plan archive retention'))
      setArchiveRetentionActionMessage('')
    }
  }

  const closeApplyRetentionConfirm = () => {
    applyRetentionCheckSeqRef.current += 1
    setConfirmApplyRetention(false)
    setApplyRetentionCheck(null)
  }

  const openApplyRetentionConfirm = async () => {
    if (!canManageSystem) {
      setArchiveRetentionActionError('Current session cannot manage archive retention.')
      setArchiveRetentionActionMessage('')
      return
    }
    const seq = ++applyRetentionCheckSeqRef.current
    const policyKey = savedArchiveRetentionPolicyKey
    const previousCount = archiveRetentionPlan ? archiveRetentionPlan.summary.candidate_count : null
    setConfirmApplyRetention(true)
    setApplyRetentionCheck({ status: 'loading' })
    try {
      const plan = normalizeArchiveRetentionPlan(await api.planArchiveRetention())
      if (seq !== applyRetentionCheckSeqRef.current) return
      setArchiveRetentionPlanEntry({ plan, policyKey })
      setApplyRetentionCheck({ status: 'ready', plan, policyKey, previousCount })
    } catch (error: unknown) {
      if (seq !== applyRetentionCheckSeqRef.current) return
      setApplyRetentionCheck({ status: 'error', message: getErrorMessage(error, 'Unable to re-check the retention plan') })
    }
  }

  const applyArchiveRetention = async () => {
    if (!canManageSystem) {
      setArchiveRetentionActionError('Current session cannot manage archive retention.')
      setArchiveRetentionActionMessage('')
      return
    }
    const check = applyRetentionCheck
    if (
      check?.status !== 'ready'
      || check.policyKey !== savedArchiveRetentionPolicyKey
      || retentionDirty
      || !check.plan.summary.candidate_count
    ) return
    const policyKey = savedArchiveRetentionPolicyKey
    closeApplyRetentionConfirm()
    try {
      const plan = normalizeArchiveRetentionPlan(await api.applyArchiveRetention(check.plan.plan_fingerprint))
      setArchiveRetentionPlanEntry({ plan, policyKey })
      setArchiveRetentionActionMessage(`Retention apply pruned ${plan.summary.pruned_count} archive${plan.summary.pruned_count === 1 ? '' : 's'}${plan.summary.failed_count ? ` with ${plan.summary.failed_count} failure${plan.summary.failed_count === 1 ? '' : 's'}` : ''}.`)
      setArchiveRetentionActionError('')
    } catch (error: unknown) {
      const changed = retentionPlanChangedPayload(error)
      if (changed) {
        // The controller pruned nothing: show the plan it would run now and let
        // the admin review it and apply again.
        setArchiveRetentionPlanEntry({ plan: changed.plan, policyKey })
        setArchiveRetentionActionError(`The retention plan changed since you confirmed it; nothing was pruned. It now matches ${changed.plan.summary.candidate_count} archive${changed.plan.summary.candidate_count === 1 ? '' : 's'}. Review it and apply again.`)
        setArchiveRetentionActionMessage('')
        return
      }
      setArchiveRetentionActionError(getErrorMessage(error, 'Unable to apply archive retention'))
      setArchiveRetentionActionMessage('')
    }
  }

  const refreshUsageAccounting = async () => {
    try {
      const [usageResponse, snapshotResponse] = await Promise.all([
        api.getUsageAccounting(activeProject?.id),
        api.listUsageAccountingSnapshots(activeProject?.id),
      ])
      setUsageAccounting(usageResponse)
      setUsageSnapshots(snapshotResponse.snapshots || [])
      setUsageActionMessage('Usage accounting refreshed.')
      setUsageActionError('')
    } catch (error: unknown) {
      setUsageActionError(getErrorMessage(error, 'Unable to refresh usage accounting'))
      setUsageActionMessage('')
    }
  }

  const captureUsageSnapshot = async () => {
    if (!canManageSystem) {
      setUsageActionError('Current session cannot capture usage snapshots.')
      setUsageActionMessage('')
      return
    }
    let snapshot: UsageAccountingSnapshot
    try {
      snapshot = await api.captureUsageAccountingSnapshot(activeProject?.id)
    } catch (error: unknown) {
      setUsageActionError(getErrorMessage(error, 'Unable to capture usage snapshot'))
      setUsageActionMessage('')
      return
    }

    // The POST response is authoritative. Publish it before reconciliation so
    // a failed list request cannot make a committed capture look retryable.
    setUsageSnapshots(previous => [snapshot, ...previous.filter(candidate => candidate.id !== snapshot.id)])
    setUsageAccounting(snapshot.usage)
    setUsageActionMessage(`Usage snapshot captured for ${snapshot.usage.totals.run_count} run${snapshot.usage.totals.run_count === 1 ? '' : 's'}.`)
    setUsageActionError('')
    try {
      const response = await api.listUsageAccountingSnapshots(activeProject?.id)
      const listed = response.snapshots || []
      setUsageSnapshots(listed.some(candidate => candidate.id === snapshot.id)
        ? listed
        : [snapshot, ...listed])
    } catch {
      setUsageActionError('The usage snapshot was captured, but the snapshot list could not be refreshed. The capture succeeded—do not capture again. Use Refresh for GET-only synchronization.')
    }
  }

  const exportUsageAccounting = async () => {
    setUsageActionMessage('')
    setUsageActionError('')
    try {
      const blob = await api.downloadUsageAccounting(activeProject?.id)
      const date = new Date().toISOString().slice(0, 10)
      const outcome = await downloadBlob(blob, `apexload-usage-accounting-${date}.csv`)
      if (outcome === 'cancelled') return
      setUsageActionMessage('Usage accounting export downloaded.')
      setUsageActionError('')
    } catch (error: unknown) {
      setUsageActionError(getErrorMessage(error, 'Unable to export usage accounting'))
      setUsageActionMessage('')
    }
  }

  const updateAuth = <K extends keyof DashboardSystemSettings['auth'],>(key: K, value: DashboardSystemSettings['auth'][K]) => {
    setSettings((prev) => ({
      ...prev,
      auth: {
        ...prev.auth,
        [key]: value,
        ...(key === 'mode' && value !== 'oidc' ? { provider: undefined } : {}),
      },
    }))
    if ((key === 'mode' && value !== 'oidc') || (key === 'provider' && value !== 'entra')) {
      clearCapacityDraftPrefix('auth.')
    }
    setSaveMessage('')
    setRequestError('')
  }

  const refreshAuthDiagnostics = useCallback(async () => {
    try {
      const response = await api.getAuthDiagnostics()
      setAuthDiagnostics(response)
    } catch {
      setAuthDiagnostics(null)
    }
  }, [api])

  const saveSettings = useCallback(async (): Promise<boolean> => {
    if (validationErrors.length > 0) setSaveAttempted(true)
    if (!canSave || settingsMutationBusyRef.current) return false
    settingsMutationBusyRef.current = true
    setSettingsMutationBusy(true)
    try {
      const response = normalizeDashboardSystemSettings(await api.updateSystemSettings(settings))
      setSettings(response)
      setSavedSettings(response)
      clampSelectedRowBounds(response)
      setCapacityFieldDrafts({})
      setTouchedFields({})
      setSaveAttempted(false)
      setSaveRecovery('')
      await refreshAuthDiagnostics()
      notifyAdminSupportStatusChanged()
      setSaveMessage('Settings saved.')
      setRequestError('')
      return true
    } catch (error: unknown) {
      const guidance = describeSettingsSaveError(
        error instanceof ApiError ? error.status : undefined,
        getErrorMessage(error, 'Unable to save settings'),
      )
      setRequestError(guidance.message)
      setSaveRecovery(guidance.offerReload ? 'reload' : '')
      if (guidance.focusSection) {
        if (onDestinationChangeRef.current && guidance.focusSection === 'capacity' && guidance.focusCapacitySubsection === 'reservations') {
          onDestinationChangeRef.current('allocations', undefined, { preserveDraft: true })
        } else {
          setActiveSection(guidance.focusSection)
          if (guidance.focusCapacitySubsection) {
            setActiveCapacitySubsection(guidance.focusCapacitySubsection)
          }
        }
      }
      setSaveMessage('')
      return false
    } finally {
      settingsMutationBusyRef.current = false
      setSettingsMutationBusy(false)
    }
  }, [api, canSave, clampSelectedRowBounds, refreshAuthDiagnostics, settings, validationErrors.length])

  const resetSettings = useCallback(async () => {
    if (!canManageSystem || settingsMutationBusyRef.current) return
    settingsMutationBusyRef.current = true
    setSettingsMutationBusy(true)
    try {
      const response = normalizeDashboardSystemSettings(await api.updateSystemSettings({
        ...DEFAULT_SETTINGS,
        revision: savedSettings.revision,
      }))
      setSettings(response)
      setSavedSettings(response)
      clampSelectedRowBounds(response)
      setCapacityFieldDrafts({})
      setTouchedFields({})
      setSaveAttempted(false)
      setSaveRecovery('')
      await refreshAuthDiagnostics()
      notifyAdminSupportStatusChanged()
      setSaveMessage('Settings reset to defaults.')
      setRequestError('')
      setConfirmingResetAll(false)
    } catch (error: unknown) {
      const guidance = describeSettingsSaveError(
        error instanceof ApiError ? error.status : undefined,
        getErrorMessage(error, 'Unable to reset settings'),
      )
      setRequestError(guidance.message)
      setSaveRecovery(guidance.offerReload ? 'reload' : '')
      setSaveMessage('')
      setConfirmingResetAll(false)
    } finally {
      settingsMutationBusyRef.current = false
      setSettingsMutationBusy(false)
    }
  }, [api, canManageSystem, clampSelectedRowBounds, refreshAuthDiagnostics, savedSettings.revision])

  const discardChanges = useCallback(() => {
    if (settingsMutationBusyRef.current) return
    setSettings(savedSettings)
    clampSelectedRowBounds(savedSettings)
    setCapacityFieldDrafts({})
    setTouchedFields(initialTouchedForSettings(savedSettings))
    setSaveAttempted(false)
    setSaveMessage('')
    setRequestError('')
    setSaveRecovery('')
  }, [clampSelectedRowBounds, savedSettings])

  const applyGeneratorPreset = (preset: typeof GENERATOR_PRESETS[number]) => {
    setSettings(prev => ({
      ...prev,
      capacity_planning: {
        ...prev.capacity_planning,
        generator: {
          cpu_cores: preset.cpu_cores,
          memory_mb: preset.memory_mb,
          network_mbps: preset.network_mbps,
          max_vusers: preset.max_vusers,
        },
      },
    }))
    clearCapacityDraftPrefix('capacity_planning.generator.')
    setSaveMessage('')
    setRequestError('')
  }

  const applyOIDCProviderPreset = (preset: typeof OIDC_PROVIDER_PRESETS[number]) => {
    setSettings(prev => ({
      ...prev,
      auth: {
        ...prev.auth,
        mode: 'oidc',
        provider: preset.id === 'entra' ? 'entra' : undefined,
        ...(preset.id === 'entra' ? {
          entra_cloud: prev.auth.entra_cloud ?? 'public',
          redirect_url: prev.auth.redirect_url || (window.location.protocol === 'https:' ? window.location.origin + '/api/v1/auth/callback' : ''),
        } : {}),
        provider_name: preset.provider_name,
        scopes: [...preset.scopes],
        roles_claim: preset.roles_claim,
        project_roles_claim: preset.project_roles_claim,
        client_secret_env_var: preset.client_secret_env_var,
        session_secret_env_var: preset.session_secret_env_var,
        logout_url: preset.id === 'entra'
          ? (window.location.protocol === 'https:' ? window.location.origin + '/?signed_out=1' : '')
          : preset.logout_url,
      },
    }))
    if (preset.id !== 'entra') {
      clearCapacityDraftPrefix('auth.')
    }
    setSaveMessage('')
    setRequestError('')
  }

  const applyLiveGeneratorPreset = async () => {
    try {
      const inventory = await api.getSystemInventory()
      const preset = deriveLiveGeneratorPreset(inventory)
      setSettings(prev => applyLiveGeneratorPresetToSettings(prev, preset))
      const updatedDraftFields = new Set<string>([
        'capacity_planning.generator.max_vusers',
        'capacity_planning.availability.configured_available_generators',
        ...(preset.cpuCores !== undefined ? ['capacity_planning.generator.cpu_cores'] : []),
        ...(preset.memoryMB !== undefined ? ['capacity_planning.generator.memory_mb'] : []),
      ])
      setCapacityFieldDrafts(prev => Object.fromEntries(
        Object.entries(prev).filter(([field]) => !updatedDraftFields.has(field)),
      ))
      const estimatedParts = [
        preset.cpuCores !== undefined ? `CPU set to ${preset.cpuCores.toLocaleString()}` : null,
        preset.memoryMB !== undefined ? `memory set to ${preset.memoryMB.toLocaleString()} MB` : null,
        `max VUsers set to ${preset.maxVUsers.toLocaleString()}`,
        `and configured available generators set to ${preset.configuredAvailableGenerators}`,
      ].filter((part): part is string => Boolean(part))
      const unchangedParts = [
        preset.cpuCores === undefined ? 'CPU (pods omitted limit)' : null,
        preset.memoryMB === undefined ? 'memory (pods omitted limit)' : null,
        'network (manual unless pod bandwidth limits are reported)',
      ].filter((part): part is string => Boolean(part))
      setSaveMessage(`Estimated from ${preset.generatorCount} connected load generator pod${preset.generatorCount === 1 ? '' : 's'}: ${estimatedParts.join(', ')}. Unchanged: ${unchangedParts.join(', ')}.`)
      setRequestError('')
    } catch (error: unknown) {
      setRequestError(getErrorMessage(error, 'Unable to estimate generator capacity from live pods'))
      setSaveMessage('')
    }
  }

  const orderedSectionIds = mergeSettingsOrder(sectionOrder)
  const getSectionOrder = (id: SettingsSectionId) => orderedSectionIds.indexOf(id)
  const sectionClass = 'settings-card'

  const createApplication = async (): Promise<boolean> => {
    const name = newApplicationName.trim()
    if (!name) return true
    // A double-click must not commit the same application twice.
    if (applicationCreateBusyRef.current) {
      // Reached by a guard-save racing an in-flight click; name the real
      // cause so the guard modal's generic failure text isn't misleading.
      setApplicationActionError('An application create is already in progress. Wait for it to finish, then try again.')
      return false
    }
    applicationCreateBusyRef.current = true
    setApplicationCreateBusy(true)
    const projectId = newApplicationProjectId || activeProject?.id
    try {
      await createAndSelectApplication(name, projectId)
      setNewApplicationName('')
      setNewApplicationProjectId('')
      applicationProjectPinExplicitRef.current = false
      setApplicationActionError('')
      return true
    } catch (error: unknown) {
      setApplicationActionError(getErrorMessage(error, 'Unable to create application'))
      return false
    } finally {
      applicationCreateBusyRef.current = false
      setApplicationCreateBusy(false)
    }
  }

  const applyDomainSelection = (domain: Domain) => {
    setSelectedDomainId(domain.id)
    setDomainDraftName(domain.name)
    setDomainDraftDescription(domain.description || '')
    setDomainActionError('')
    setDomainActionMessage('')
    // The selection explicitly retires the outcome message; without clearing
    // the crumb, the switch-driven remount would re-read it and resurrect a
    // message this action just dismissed.
    clearSettingsBreadcrumb('apexload.settings.domainMessage')
    onDomainChange?.(domain)
  }

  const selectDomain = (domain: Domain) => {
    if (selectedDomain?.id === domain.id) return
    runGuarded(() => applyDomainSelection(domain))
  }

  const createDomain = async () => {
    if (!canManageDomains) {
      setDomainActionError('Current session cannot manage domains.')
      setDomainActionMessage('')
      return
    }
    const name = newDomainName.trim()
    if (!name) return
    let created: Awaited<ReturnType<typeof repositoryApi.createDomain>>
    try {
      created = await repositoryApi.createDomain({
        name,
        description: newDomainDescription.trim(),
      })
    } catch (error: unknown) {
      setDomainActionError(getErrorMessage(error, 'Unable to create domain'))
      setDomainActionMessage('')
      return
    }

    setNewDomainName('')
    setNewDomainDescription('')
    const createdMessage = `Domain "${created.domain.name}" created.`
    setDomainActionMessage(createdMessage)
    setDomainActionError('')
    if (!canWriteAtThisAuthority()) return
    // Reconcile the domain list BEFORE switching scope: the switch remounts
    // this page, and a warning discovered after the remount would be set on a
    // dead instance and written as a breadcrumb nothing re-reads. With the
    // refresh settled first, every outcome is known while this instance is
    // still alive, and both crumbs are on disk before the remount.
    try {
      await onDomainsRefresh?.(created.domain.id, { preserveDomain: created.domain })
      if (!canWriteAtThisAuthority()) return
      setDomainReconciliationWarning(null)
      clearSettingsBreadcrumb('apexload.settings.domainWarning')
    } catch {
      if (!canWriteAtThisAuthority()) return
      const warning = {
        message: `Domain "${created.domain.name}" was created, but the domain list could not be refreshed. The create succeeded—do not create it again. Retry synchronization below.`,
        preferredId: created.domain.id,
        preserveDomain: created.domain,
      }
      writeSettingsBreadcrumb('apexload.settings.domainWarning', warning)
      setDomainReconciliationWarning(warning)
    }
    // The domain cursor moves only after the refresh settles: pointing the
    // draft at a domain the catalog does not list yet reads as an unsaved
    // rename during the refresh's network flight, and that poisons the
    // navigation guard's dirty snapshot — the switch below would then pop a
    // spurious unsaved-changes prompt on every successful create.
    setSelectedDomainId(created.domain.id)
    setDomainDraftName(created.domain.name)
    setDomainDraftDescription(created.domain.description || '')
    writeSettingsBreadcrumb('apexload.settings.domainMessage', createdMessage)
    onDomainChange?.(created.domain)
  }

  const persistDomain = async (): Promise<boolean> => {
    if (!selectedDomain) return true
    if (!canManageDomains) {
      setDomainActionError('Current session cannot manage domains.')
      setDomainActionMessage('')
      return false
    }
    if (domainDraftValidationError) {
      setDomainActionError(domainDraftValidationError)
      setDomainActionMessage('')
      return false
    }
    let updated: Domain
    try {
      updated = await repositoryApi.updateDomain(selectedDomain.id, {
        name: domainDraftName.trim(),
        description: domainDraftDescription.trim(),
      })
    } catch (error: unknown) {
      setDomainActionError(getErrorMessage(error, 'Unable to save domain'))
      setDomainActionMessage('')
      return false
    }

    setSelectedDomainId(updated.id)
    setDomainDraftName(updated.name)
    setDomainDraftDescription(updated.description || '')
    onDomainChange?.(updated)
    const savedMessage = `Domain "${updated.name}" saved.`
    setDomainActionMessage(savedMessage)
    writeSettingsBreadcrumb('apexload.settings.domainMessage', savedMessage)
    setDomainActionError('')
    try {
      await onDomainsRefresh?.(updated.id, { preserveDomain: updated })
      setDomainReconciliationWarning(null)
      // A successful reconciliation retires any earlier warning crumb, or a
      // remount inside its freshness window would resurrect a stale
      // "do not retry" warning about a list that is now current.
      clearSettingsBreadcrumb('apexload.settings.domainWarning')
    } catch {
      const warning = {
        message: `Domain "${updated.name}" was saved, but the domain list could not be refreshed. The save succeeded—do not save it again. Retry synchronization below.`,
        preferredId: updated.id,
        preserveDomain: updated,
      }
      setDomainReconciliationWarning(warning)
      writeSettingsBreadcrumb('apexload.settings.domainWarning', warning)
    }
    return true
  }

  const saveDomain = async (): Promise<boolean> => {
    if (policySavingRef.current) return false
    policySavingRef.current = true; setPolicySaving(true)
    try { return await persistDomain() }
    finally { policySavingRef.current = false; setPolicySaving(false) }
  }

  const deleteDomain = async (domain: Domain) => {
    if (domainDeleteBusyRef.current) return
    if (!canManageDomains) {
      setDomainActionError('Current session cannot manage domains.')
      setDomainActionMessage('')
      setConfirmDeleteDomain(null)
      return
    }
    if (domain.id === 'default') {
      setDomainActionError('Default domain cannot be deleted.')
      setDomainActionMessage('')
      setConfirmDeleteDomain(null)
      return
    }
    const projectCount = projectCountByDomain.get(domain.id) || 0
    if (projectCount > 0) {
      setDomainActionError(`Domain "${domain.name}" still has ${projectCount} project${projectCount === 1 ? '' : 's'}. Move or delete those projects before deleting the domain.`)
      setDomainActionMessage('')
      setConfirmDeleteDomain(null)
      return
    }
    domainDeleteBusyRef.current = true
    setDomainDeleteBusy(true)
    setDomainActionError('')
    try {
      await repositoryApi.deleteDomain(domain.id)
    } catch (error: unknown) {
      setDomainActionError(getErrorMessage(error, 'Unable to delete domain'))
      setDomainActionMessage('')
      return
    } finally {
      domainDeleteBusyRef.current = false
      setDomainDeleteBusy(false)
    }

    const fallbackDomain = domains.find(candidate => candidate.id !== domain.id) || null
    const deletedMessage = `Domain "${domain.name}" deleted.`
    setConfirmDeleteDomain(null)
    // Reconcile BEFORE the fallback switch, for the same reason as createDomain:
    // the switch remounts this page, and the warning must be known and written
    // while this instance is still alive.
    try {
      await onDomainsRefresh?.(fallbackDomain?.id, { removeDomainId: domain.id })
      setDomainReconciliationWarning(null)
      clearSettingsBreadcrumb('apexload.settings.domainWarning')
    } catch {
      const warning = {
        message: `Domain "${domain.name}" was deleted, but the domain list could not be refreshed. The delete succeeded—do not delete it again. Retry synchronization below.`,
        preferredId: fallbackDomain?.id,
        removeDomainId: domain.id,
      }
      writeSettingsBreadcrumb('apexload.settings.domainWarning', warning)
      setDomainReconciliationWarning(warning)
    }
    if (fallbackDomain) {
      setSelectedDomainId(fallbackDomain.id)
      writeSettingsBreadcrumb('apexload.settings.domainMessage', deletedMessage)
      onDomainChange?.(fallbackDomain)
    } else {
      setSelectedDomainId('')
    }
    setDomainActionMessage(deletedMessage)
    setDomainActionError('')
  }

  const retryDomainReconciliation = async () => {
    if (!domainReconciliationWarning) return
    try {
      await onDomainsRefresh?.(domainReconciliationWarning.preferredId, {
        preserveDomain: domainReconciliationWarning.preserveDomain,
        removeDomainId: domainReconciliationWarning.removeDomainId,
      })
      setDomainReconciliationWarning(null)
      // Also retire the breadcrumb, or a remount within its freshness window
      // would resurrect a warning the retry just resolved.
      clearSettingsBreadcrumb('apexload.settings.domainWarning')
    } catch {
      // Keep the warning visible: this retry reconciles the catalog and must
      // never replay the already-committed mutation.
    }
  }

  const applyProjectSelection = (project: Project | null) => {
    setSelectedProjectId(project?.id || '')
    setProjectDraftName(project?.name || '')
    setProjectDraftRules(toDraftRedactionRules(project?.settings?.redaction_rules))
    setProjectDraftMaxConcurrentTests(project?.settings?.max_concurrent_tests !== undefined ? String(project.settings.max_concurrent_tests) : '')
    setProjectDraftMaxVUsers(project?.settings?.max_vusers !== undefined ? String(project.settings.max_vusers) : '')
    setProjectDraftMaxVUsersPerTest(project?.settings?.max_vusers_per_test !== undefined ? String(project.settings.max_vusers_per_test) : '')
    setProjectDraftMaxTestDurationMinutes(project?.settings?.max_test_duration_minutes !== undefined ? String(project.settings.max_test_duration_minutes) : '')
    loadProjectGitHubDraft(project?.settings?.github)
    setProjectActionError('')
    setProjectActionMessage('')
  }

  const selectProject = (project: Project | null) => {
    // Re-clicking the highlighted card is still meaningful when the workspace
    // project has drifted away from it, so only skip when both agree.
    if (selectedProject?.id === project?.id && activeProject?.id === project?.id) return
    runGuarded(() => {
      applyProjectSelection(project)
      // The catalog cursor and the workspace project are the same choice from
      // the operator's point of view: picking a project here is what every
      // other surface (sidebar, Apps & Releases, data pools) reads.
      if (project) setActiveProject(project)
    })
  }

  const createProject = async (): Promise<boolean> => {
    if (!canManageProjects) {
      setProjectActionError('Current session cannot manage projects.')
      setProjectActionMessage('')
      return false
    }
    const name = newProjectName.trim()
    if (!name) return true
    const domainId = newProjectDomainId || selectedDomain?.id
    try {
      const created = await createAndSelectProject({ name, domain_id: domainId })
      commitSettingsProject(created)
      setNewProjectName('')
      setNewProjectDomainId('')
      applyProjectSelection(created)
      setProjectActionMessage(`Project "${created.name}" created.`)
      return true
    } catch (error: unknown) {
      setProjectActionError(getErrorMessage(error, 'Unable to create project'))
      setProjectActionMessage('')
      return false
    }
  }

  const updateProjectRule = (index: number, key: keyof DraftRedactionRule, value: string) => {
    setProjectDraftRules(prev => prev.map((rule, ruleIndex) => (ruleIndex === index ? { ...rule, [key]: value } : rule)))
    setProjectActionError('')
    setProjectActionMessage('')
  }

  const addProjectRule = () => {
    setProjectDraftRules(prev => [...prev, { name: '', pattern: '', replacement: '' }])
    setProjectActionError('')
    setProjectActionMessage('')
  }

  const removeProjectRule = (index: number) => {
    setProjectDraftRules(prev => prev.filter((_, ruleIndex) => ruleIndex !== index))
    setProjectActionError('')
    setProjectActionMessage('')
  }

	const persistProjectCompliance = async (): Promise<{ project: Project; error?: never } | { project: null; error: string }> => {
		if (!selectedProject) return { project: null, error: '' }
    if (!canManageProjects) {
      const errorMessage = 'Current session cannot manage this project.'
      setProjectActionError(errorMessage)
      setProjectActionMessage('')
			return { project: null, error: errorMessage }
    }
    if (projectDraftValidationError) {
      setProjectActionError(projectDraftValidationError)
      setProjectActionMessage('')
			return { project: null, error: projectDraftValidationError }
    }

    try {
      const updated = await updateProject(selectedProject.id, {
        name: projectDraftName.trim(),
		settings: buildProjectSettingsDraft(projectDraftRules, projectDraftMaxConcurrentTests, projectDraftMaxVUsers, projectDraftMaxVUsersPerTest, projectDraftMaxTestDurationMinutes, buildProjectGitHubDraft(selectedProject?.settings?.github), selectedProject?.settings?.pool_quotas, selectedProject?.settings?.features),
      })
      commitSettingsProject(updated)
      applyProjectSelection(updated)
      setProjectActionMessage(`Saved project governance defaults for ${updated.name}.`)
			return { project: updated }
    } catch (error: unknown) {
      const errorMessage = getErrorMessage(error, 'Unable to save project governance defaults')
      setProjectActionError(errorMessage)
      setProjectActionMessage('')
			return { project: null, error: errorMessage }
    }
  }

  const discardDomainChanges = () => {
    setDomainDraftName(selectedDomain?.name || '')
    setDomainDraftDescription(selectedDomain?.description || '')
    setDomainActionError('')
    setDomainActionMessage('')
  }

  const saveProjectCompliance = async (): Promise<Project | null> => {
    if (policySavingRef.current) return null
    policySavingRef.current = true; setPolicySaving(true)
    try { return (await persistProjectCompliance()).project }
    finally { policySavingRef.current = false; setPolicySaving(false) }
  }

  const runProjectGovernanceSave = async (
    commitCompliance: boolean,
    commitQuotas: boolean,
    surfaceGlobalError: boolean,
  ): Promise<boolean> => {
    if (!canWriteAtThisAuthority() || policySavingRef.current) return false
    policySavingRef.current = true
    setPolicySaving(true)
    try {
      let authoritativeProject: Project | undefined
      if (commitCompliance) {
        const result = await persistProjectCompliance()
        if (!result.project) {
          if (surfaceGlobalError && activeSection !== 'projects' && result.error) {
            setProjectActionError(result.error, true)
          }
          return false
        }
        authoritativeProject = result.project
      }
      if (commitQuotas) {
        if (!canWriteAtThisAuthority()) return false
        const quotaTarget = authoritativeProject || selectedProject
        const ok = await poolQuotaDraftRef.current?.save(quotaTarget ?? undefined)
        if (!ok) {
          setProjectActionMessage('')
          const message = `Failed to save pool quotas for ${quotaTarget?.name || 'selected project'}.`
          setProjectActionError(message, surfaceGlobalError && activeSection !== 'projects')
          return false
        }
        setProjectActionError('')
        setProjectActionMessage(
          commitCompliance
            ? `Saved project governance defaults and pool quotas for ${quotaTarget?.name || 'selected project'}.`
            : `Saved pool quotas for ${quotaTarget?.name || 'selected project'}.`,
        )
      }
      return true
    } finally {
      policySavingRef.current = false
      setPolicySaving(false)
    }
  }

  const saveProjectGovernancePanel = async () => {
    if (!selectedProject) return
    await runProjectGovernanceSave(projectHasUnsavedChanges, poolQuotaDraftDirty, false)
  }

  const discardProjectChanges = () => {
    setProjectDraftName(selectedProject?.name || '')
    setProjectDraftRules(toDraftRedactionRules(selectedProject?.settings?.redaction_rules))
    setProjectDraftMaxConcurrentTests(selectedProject?.settings?.max_concurrent_tests !== undefined ? String(selectedProject.settings.max_concurrent_tests) : '')
    setProjectDraftMaxVUsers(selectedProject?.settings?.max_vusers !== undefined ? String(selectedProject.settings.max_vusers) : '')
    setProjectDraftMaxVUsersPerTest(selectedProject?.settings?.max_vusers_per_test !== undefined ? String(selectedProject.settings.max_vusers_per_test) : '')
    setProjectDraftMaxTestDurationMinutes(selectedProject?.settings?.max_test_duration_minutes !== undefined ? String(selectedProject.settings.max_test_duration_minutes) : '')
    loadProjectGitHubDraft(selectedProject?.settings?.github)
    setProjectActionError('')
    setProjectActionMessage('')
  }

  const applicationCreateDraftDirty = Boolean(newApplicationName.trim())
  const releaseCreateDraftDirty = Boolean(activeApplication && newReleaseName.trim())
  const applicationRenameDraftDirty = renamingApplicationId !== null
    && renamingApplicationName !== null
    && renamingApplicationOriginalName !== null
    && renamingApplicationName.trim() !== renamingApplicationOriginalName
  const releaseRenameDraftDirty = renamingReleaseId !== null
    && renamingReleaseApplicationId !== null
    && renamingReleaseOriginalName !== null
    && renamingReleaseName.trim() !== renamingReleaseOriginalName
  const projectCreateDraftDirty = Boolean(newProjectName.trim())
  const hasAnyUnsavedChanges = hasUnsavedChanges
    || domainHasUnsavedChanges
    || projectHasUnsavedChanges
    || applicationCreateDraftDirty
    || releaseCreateDraftDirty
    || applicationRenameDraftDirty
    || releaseRenameDraftDirty
    || projectCreateDraftDirty
    || poolQuotaDraftDirty
    || featureAccessDirty
  const canSaveAllSettingsChanges = hasAnyUnsavedChanges && !policySaving && !authorityWritesHeld
    && (!hasUnsavedChanges || canSave)
    && (!domainHasUnsavedChanges || (canManageDomains && !domainDraftValidationError))
    && (!projectHasUnsavedChanges || (canManageProjects && !projectDraftValidationError))
    && (!applicationRenameDraftDirty || Boolean(renamingApplicationName?.trim()))
    && (!releaseCreateDraftDirty || canManageProjects)
    && (!releaseRenameDraftDirty || Boolean(renamingReleaseName.trim()))
    && (!projectCreateDraftDirty || canManageProjects)
    && (!poolQuotaDraftDirty || canManageProjects)
    && (!featureAccessDirty || canManageSystem)
  const saveAllSettingsChanges = async (): Promise<boolean> => {
    const saveIfCurrent = async (save: () => Promise<boolean | undefined>) => canWriteAtThisAuthority() && await save()
    if (hasUnsavedChanges && !(await saveIfCurrent(saveSettings))) return false
    if (domainHasUnsavedChanges && !(await saveIfCurrent(saveDomain))) return false
    if ((projectHasUnsavedChanges || poolQuotaDraftDirty) && !(await saveIfCurrent(() => runProjectGovernanceSave(projectHasUnsavedChanges, poolQuotaDraftDirty, true)))) return false
    if (featureAccessDirty && !(await saveIfCurrent(async () => featureAccessRef.current?.save()))) return false
    if (applicationRenameDraftDirty && !(await saveIfCurrent(confirmRenameApplication))) return false
    if (releaseRenameDraftDirty && !(await saveIfCurrent(confirmRenameRelease))) return false
    // Creating an application changes the active application scope, so commit
    // a pending release draft for the current application first.
    if (releaseCreateDraftDirty && !(await saveIfCurrent(createRelease))) return false
    if (applicationCreateDraftDirty && !(await saveIfCurrent(createApplication))) return false
    // Creating a project changes the global active-project scope, so commit it
    // after drafts bound to the previous project have been saved.
    if (projectCreateDraftDirty && !(await saveIfCurrent(createProject))) return false
    return canWriteAtThisAuthority()
  }
  const discardAllSettingsChanges = () => {
    discardChanges()
    discardDomainChanges()
    discardProjectChanges()
    poolQuotaDraftRef.current?.discard()
    featureAccessRef.current?.discard()
    setNewApplicationName('')
    setNewReleaseName('')
    setNewApplicationProjectId('')
    applicationProjectPinExplicitRef.current = false
    setRenamingApplicationId(null)
    setRenamingApplicationName(null)
    setRenamingApplicationOriginalName(null)
    setRenamingApplicationUpdatedAt('')
    setRenamingReleaseId(null)
    setRenamingReleaseName('')
    setRenamingReleaseOriginalName(null)
    setRenamingReleaseApplicationId(null)
    setRenamingReleaseUpdatedAt('')
    setNewProjectName('')
    setNewProjectDomainId('')
  }
  const hasAnyUnsavedChangesRef = useRef(false)
  hasAnyUnsavedChangesRef.current = hasAnyUnsavedChanges
  const saveAllSettingsChangesRef = useRef<() => Promise<boolean>>(async () => false)
  saveAllSettingsChangesRef.current = saveAllSettingsChanges
  const discardAllSettingsChangesRef = useRef<() => void>(() => {})
  discardAllSettingsChangesRef.current = discardAllSettingsChanges
  const settingsNavigationGuard = useMemo<NavigationGuard>(() => ({
    id: 'system-settings',
    label: 'Settings',
    isDirty: () => hasAnyUnsavedChangesRef.current,
    save: () => saveAllSettingsChangesRef.current(),
    discard: () => discardAllSettingsChangesRef.current(),
  }), [])
  useNavigationGuard(settingsNavigationGuard, hasAnyUnsavedChanges)

  const selectApplication = (application: Application) => {
    if (activeApplication?.id === application.id) return
    runGuarded(() => setActiveApplication(application))
  }

  const selectRelease = (release: Release) => {
    if (release.archived_at || activeRelease?.id === release.id) return
    runGuarded(() => setActiveRelease(release))
  }

  const startRenamingApplication = () => {
    if (!activeApplication) return
    setRenamingApplicationId(activeApplication.id)
    setRenamingApplicationName(activeApplication.name)
    setRenamingApplicationOriginalName(activeApplication.name)
    setRenamingApplicationUpdatedAt(activeApplication.updated_at)
  }

  async function confirmRenameApplication(): Promise<boolean> {
    if (!canWriteAtThisAuthority() || !renamingApplicationId || renamingApplicationName === null) return false
    const name = renamingApplicationName.trim()
    if (!name) return false
    let updated: Application
    try {
      updated = await applicationApi.updateApplication(renamingApplicationId, { name, updated_at: renamingApplicationUpdatedAt })
    } catch (error: unknown) {
      setApplicationActionError(getErrorMessage(error, 'Unable to rename application'))
      return false
    }

    // The mutation has committed. Reflect that authoritative response and exit
    // edit mode before the best-effort list reconciliation so a failed GET is
    // never presented as a failed (and therefore tempting to repeat) rename.
    setActiveApplication(updated)
    setApplicationActionError('')
    setRenamingApplicationId(null)
    setRenamingApplicationName(null)
    setRenamingApplicationOriginalName(null)
    setRenamingApplicationUpdatedAt('')
    try {
      await refreshApplications({ preserveApplication: updated })
      setApplicationReconciliationWarning(null)
    } catch {
      setApplicationReconciliationWarning({
        message: `Application "${updated.name}" was renamed, but the application list could not be refreshed. The rename succeeded—do not rename again. Retry synchronization below.`,
        scope: 'applications',
      })
    }
    return true
  }

  const reconcileManagedReleaseCatalog = async (applicationId: string, preserveRelease?: Release) => {
    await refreshReleases(applicationId, preserveRelease ? { preserveRelease } : undefined)
    const response = await applicationApi.listReleases(applicationId, true)
    if (activeApplicationIdRef.current !== applicationId) return
    setManagedReleases(reconcileManagedReleaseSnapshots(
      response.releases || [],
      applicationId,
      committedManagedReleasesRef.current,
      managedReleaseTombstonesRef.current,
    ))
  }

  const retryApplicationReconciliation = async () => {
    try {
      if (applicationReconciliationWarning?.scope === 'releases' && applicationReconciliationWarning.applicationId) {
        await reconcileManagedReleaseCatalog(applicationReconciliationWarning.applicationId)
      } else {
        await refreshApplications()
      }
      setApplicationReconciliationWarning(null)
    } catch {
      // ApplicationProvider retains the last valid state and exposes the load
      // error; keep the committed-mutation warning until a retry succeeds.
    }
  }

  const deleteApplication = async () => {
    if (!canWriteAtThisAuthority() || !activeApplication) return
    const deleted = activeApplication
    let cleanup: Awaited<ReturnType<typeof applicationApi.deleteApplication>>
    try {
      cleanup = await applicationApi.deleteApplication(deleted.id)
    } catch (error: unknown) {
      setApplicationActionError(getErrorMessage(error, 'Unable to delete application'))
      setConfirmDeleteApp(false)
      return
    }
    removeApplication(deleted.id)
    setApplicationActionError('')
    setApplicationCleanupNotice(cleanup.external_secret_cleanup_required
      ? `Application deleted. An administrator must remove external secrets: ${(cleanup.external_secret_cleanup_names || []).join(', ')}. Provider namespace: ${cleanup.external_secret_cleanup_prefix || 'unavailable'}.`
      : '')
    setConfirmDeleteApp(false)
    try {
      await refreshApplications()
      setApplicationReconciliationWarning(null)
    } catch {
      setApplicationReconciliationWarning({
        message: `Application "${deleted.name}" was deleted, but the application list could not be refreshed. The delete succeeded—do not delete again. Retry synchronization below.`,
        scope: 'applications',
      })
    }
  }

  const createRelease = async (): Promise<boolean> => {
    if (!activeApplication) return false
    if (!canManageProjects) {
      setApplicationActionError('Current session cannot manage releases.')
      return false
    }
    const name = newReleaseName.trim()
    if (!name) return true
    if (releaseCreateBusyRef.current) {
      setApplicationActionError('A release create is already in progress. Wait for it to finish, then try again.')
      return false
    }
    releaseCreateBusyRef.current = true
    setReleaseCreateBusy(true)
    const applicationId = activeApplication.id
    let created: Release
    try {
      created = await applicationApi.createRelease(applicationId, { name })
    } catch (error: unknown) {
      if (activeApplicationIdRef.current === applicationId) {
        setApplicationActionError(getErrorMessage(error, 'Unable to create release'))
      }
      return false
    } finally {
      releaseCreateBusyRef.current = false
      setReleaseCreateBusy(false)
    }
    const releaseApplicationId = created.application_id || applicationId
    committedManagedReleasesRef.current.set(created.id, created)
    if (activeApplicationIdRef.current !== releaseApplicationId) return true
    setManagedReleases(prev => [created, ...prev.filter(release => release.id !== created.id)])
    setActiveRelease(created)
    setNewReleaseName('')
    setApplicationActionError('')
    try {
      await reconcileManagedReleaseCatalog(releaseApplicationId, created)
      if (activeApplicationIdRef.current === releaseApplicationId) {
        setApplicationReconciliationWarning(null)
      }
    } catch {
      if (activeApplicationIdRef.current === releaseApplicationId) {
        setApplicationReconciliationWarning({
          message: `Release "${created.name}" was created, but the release list could not be refreshed. The create succeeded—do not create again. Retry synchronization below.`,
          scope: 'releases',
          applicationId: releaseApplicationId,
        })
      }
    }
    return true
  }

  const startRenamingRelease = (release: Release) => {
    setRenamingReleaseId(release.id)
    setRenamingReleaseName(release.name)
    setRenamingReleaseOriginalName(release.name)
    setRenamingReleaseApplicationId(release.application_id)
    setRenamingReleaseUpdatedAt(release.updated_at)
  }

  async function confirmRenameRelease(): Promise<boolean> {
    if (!canWriteAtThisAuthority() || !renamingReleaseId || !renamingReleaseApplicationId) return false
    const name = renamingReleaseName.trim()
    if (!name) return false
    const applicationId = renamingReleaseApplicationId
    let updated: Release
    try {
      updated = await applicationApi.updateRelease(renamingReleaseId, { name, updated_at: renamingReleaseUpdatedAt })
    } catch (error: unknown) {
      setApplicationActionError(getErrorMessage(error, 'Unable to rename release'))
      return false
    }
    const releaseApplicationId = updated.application_id || applicationId
    committedManagedReleasesRef.current.set(updated.id, updated)
    if (activeApplicationIdRef.current === releaseApplicationId) {
      setManagedReleases(prev => prev.some(release => release.id === updated.id)
        ? prev.map(release => release.id === updated.id ? updated : release)
        : [updated, ...prev])
    }
    if (!updated.archived_at && activeRelease?.id === updated.id) setActiveRelease(updated)
    setApplicationActionError('')
    setRenamingReleaseId(null)
    setRenamingReleaseName('')
    setRenamingReleaseOriginalName(null)
    setRenamingReleaseApplicationId(null)
    setRenamingReleaseUpdatedAt('')
    try {
      await reconcileManagedReleaseCatalog(releaseApplicationId, updated)
      setApplicationReconciliationWarning(null)
    } catch {
      setApplicationReconciliationWarning({
        message: `Release "${updated.name}" was renamed, but the release list could not be refreshed. The rename succeeded—do not rename again. Retry synchronization below.`,
        scope: 'releases',
        applicationId: releaseApplicationId,
      })
    }
    return true
  }

  const archiveRelease = async (releaseId: string, releaseName: string) => {
    if (!canWriteAtThisAuthority()) return
    const results = await api.listTests({ application_id: activeApplication?.id, release_id: releaseId })
    if (!canWriteAtThisAuthority()) return
    if ((results.tests || []).length > 0) {
      setApplicationActionError(`Release "${releaseName}" still has associated results. Archive or delete those results before archiving the release.`)
      setConfirmArchiveRelease(null)
      return
    }
    const applicationId = activeApplication?.id || ''
    let archived: Release
    try {
      archived = await applicationApi.archiveRelease(releaseId)
    } catch (error: unknown) {
      setApplicationActionError(getErrorMessage(error, 'Unable to archive release'))
      setConfirmArchiveRelease(null)
      return
    }
    const releaseApplicationId = archived.application_id || applicationId
    committedManagedReleasesRef.current.set(archived.id, archived)
    setManagedReleases(prev => prev.some(release => release.id === archived.id)
      ? prev.map(release => release.id === archived.id ? archived : release)
      : [archived, ...prev])
    // Shared release scope excludes archived rows. Apply that committed
    // removal before the list GET so a failed reconciliation cannot leave the
    // archived release selected elsewhere in the dashboard.
    removeRelease(archived.id)
    setApplicationActionError('')
    setConfirmArchiveRelease(null)
    try {
      await reconcileManagedReleaseCatalog(releaseApplicationId)
      setApplicationReconciliationWarning(null)
    } catch {
      setApplicationReconciliationWarning({
        message: `Release "${releaseName}" was archived, but the release list could not be refreshed. The archive succeeded—do not archive again. Retry synchronization below.`,
        scope: 'releases',
        applicationId: releaseApplicationId,
      })
    }
  }

  const deleteRelease = async (releaseId: string, releaseName: string) => {
    if (!canWriteAtThisAuthority()) return
    const results = await api.listTests({ application_id: activeApplication?.id, release_id: releaseId })
    if (!canWriteAtThisAuthority()) return
    if ((results.tests || []).length > 0) {
      setApplicationActionError(`Release "${releaseName}" still has associated results. Archive or delete those results before deleting the release.`)
      setConfirmDeleteRelease(null)
      return
    }
    const applicationId = activeApplication?.id || ''
    try {
      await applicationApi.deleteRelease(releaseId)
    } catch (error: unknown) {
      setApplicationActionError(getErrorMessage(error, 'Unable to delete release'))
      setConfirmDeleteRelease(null)
      return
    }
    managedReleaseTombstonesRef.current.add(releaseId)
    committedManagedReleasesRef.current.delete(releaseId)
    setManagedReleases(prev => prev.filter(release => release.id !== releaseId))
    removeRelease(releaseId)
    setApplicationActionError('')
    setConfirmDeleteRelease(null)
    try {
      await reconcileManagedReleaseCatalog(applicationId)
      setApplicationReconciliationWarning(null)
    } catch {
      setApplicationReconciliationWarning({
        message: `Release "${releaseName}" was deleted, but the release list could not be refreshed. The delete succeeded—do not delete again. Retry synchronization below.`,
        scope: 'releases',
        applicationId,
      })
    }
  }

  const addNotificationWebhook = () => {
    setSettings(current => ({
      ...current,
      notifications: {
        ...current.notifications,
        webhooks: [
          ...current.notifications.webhooks,
          {
            name: '',
            enabled: true,
            url: '',
            format: 'slack',
            events: [],
            api_token: '',
            entity_selector: '',
          },
        ],
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateNotificationWebhook = (index: number, updates: Partial<DashboardSystemSettings['notifications']['webhooks'][number]>) => {
    setSettings(current => ({
      ...current,
      notifications: {
        ...current.notifications,
        webhooks: current.notifications.webhooks.map((webhook, webhookIndex) => (
          webhookIndex === index ? updateNotificationWebhookDraft(webhook, updates) : webhook
        )),
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateNotificationWebhookEvents = (index: number, eventType: string, enabled: boolean) => {
    setSettings(current => {
      const webhook = current.notifications.webhooks[index]
      if (!webhook) return current
      const currentEvents = webhook.events || []
      const nextEvents = enabled
        ? [...new Set([...currentEvents, eventType])]
        : currentEvents.filter((value) => value !== eventType)

      const canonicalOrder = NOTIFICATION_EVENTS.filter(event => nextEvents.includes(event))
      const unknownEvents = nextEvents.filter((value) => !NOTIFICATION_EVENTS.includes(value as typeof NOTIFICATION_EVENTS[number]))
      const nextOrderedEvents = [...canonicalOrder, ...unknownEvents]
      return {
        ...current,
        notifications: {
          ...current.notifications,
          webhooks: current.notifications.webhooks.map((currentWebhook, webhookIndex) => (
            webhookIndex === index
              ? { ...currentWebhook, events: nextOrderedEvents }
              : currentWebhook
          )),
        },
      }
    })
    setSaveMessage('')
    setRequestError('')
  }

  const removeNotificationWebhook = (index: number) => {
    setSettings(current => ({
      ...current,
      notifications: {
        ...current.notifications,
        webhooks: current.notifications.webhooks.filter((_, webhookIndex) => webhookIndex !== index),
      },
    }))
    setTouchedFields(prev => shiftIndexedRecordOnRemove(prev, 'notifications.webhooks.', index))
    reconcileSelectedRowRemoval('notifications.webhooks.', index)
    setSaveMessage('')
    setRequestError('')
  }

  const updatePrometheus = (updates: Partial<DashboardSystemSettings['prometheus']>) => {
    setSettings(current => ({
      ...current,
      prometheus: {
        ...current.prometheus,
        ...updates,
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateGrafana = (updates: Partial<NonNullable<DashboardSystemSettings['grafana']>>) => {
    setSettings(current => ({ ...current, grafana: { ...DEFAULT_SETTINGS.grafana!, ...current.grafana, ...updates } }))
    setSaveMessage('')
    setRequestError('')
  }

  const updateOpenSearch = (updates: Partial<NonNullable<DashboardSystemSettings['opensearch']>>) => {
    setSettings(current => ({
      ...current,
      opensearch: {
        enabled: false,
        base_url: '',
        timeout_seconds: 10,
        ...current.opensearch,
        ...updates,
      },
    }))
    setSaveMessage('')
    setRequestError('')
  }



  const renderSettingsSubnav = <SubsectionId extends string,>(
    ariaLabel: string,
    idPrefix: string,
    subsections: readonly SettingsSubsectionDefinition<SubsectionId>[],
    activeSubsection: SubsectionId,
    setActiveSubsection: (id: SubsectionId) => void,
    summaries: Record<SubsectionId, string>,
    badges?: Partial<Record<SubsectionId, number>>,
    destinationScope?: SettingsSectionId | 'governance',
  ) => (
    <TabList className="settings-subnav" role="tablist" onKeyDown={handleTabKey} aria-label={ariaLabel}>
      {subsections.map(subsection => (
        <button
          key={subsection.id}
          id={`${idPrefix}-tab-${subsection.id}`}
          type="button"
          role="tab"
          tabIndex={activeSubsection === subsection.id ? 0 : -1}
          aria-selected={activeSubsection === subsection.id}
          aria-controls={`${idPrefix}-panel-${subsection.id}`}
          className={`settings-subnav-item ${activeSubsection === subsection.id ? 'active' : ''}`}
          onClick={() => {
            if (activeSubsection === subsection.id) return
            if (onDestinationChange && destinationScope) {
              const match = SETTINGS_DESTINATIONS.find(item => (
                destinationScope === 'governance'
                  ? item.governance === subsection.id
                  : item.section === destinationScope && item.subsection === subsection.id && !item.resource && !item.sharedAssets && item.scope !== 'browser'
              ))
              if (match) {
                selectDestination(match.id)
                return
              }
            }
            runGuarded(() => setActiveSubsection(subsection.id), ['system-settings'])
          }}
        >
          <span className="settings-subnav-label">{subsection.title}</span>
          {badges?.[subsection.id] ? (
            <span className="repository-status-pill danger settings-subnav-badge" aria-label={`${badges[subsection.id]} validation issue${badges[subsection.id] === 1 ? '' : 's'}`}>
              {badges[subsection.id]}
            </span>
          ) : null}
          <span className="settings-subnav-meta">{summaries[subsection.id]}</span>
        </button>
      ))}
    </TabList>
  )

  const sectionMessages = useMemo(() => {
    const msgs: Record<SettingsSectionId, { notices: string[]; errors: string[] }> = {
      general: { notices: [], errors: [] },
      thresholds: { notices: [], errors: [] },
      'metric-slas': { notices: [], errors: [] },
      capacity: { notices: [], errors: [] },
      domains: { notices: [], errors: [] },
      'feature-access': { notices: [], errors: [] },
      applications: { notices: [], errors: [] },
      projects: { notices: [], errors: [] },
      integrations: { notices: [], errors: [] },
    }
    if (saveMessage) msgs[activeSection].notices.push(saveMessage)
    if (requestError) msgs[activeSection].errors.push(requestError)
    if (domainActionMessage) msgs.domains.notices.push(domainActionMessage)
    if (domainActionError) msgs.domains.errors.push(domainActionError)
    if (applicationActionError) msgs.applications.errors.push(applicationActionError)
    if (projectActionMessage) msgs.projects.notices.push(projectActionMessage)
    if (projectActionErrorState.message) {
      msgs.projects.errors.push(projectActionErrorState.message)
      if (projectActionErrorState.global) msgs[activeSection].errors.push(projectActionErrorState.message)
    }
    Object.values(msgs).forEach(entry => {
      entry.notices = Array.from(new Set(entry.notices))
      entry.errors = Array.from(new Set(entry.errors))
    })
    return msgs
  }, [saveMessage, requestError, domainActionMessage, domainActionError, applicationActionError, projectActionMessage, projectActionErrorState, activeSection])

  // Shown in the top bar; pages start with their cards rather than a heading block.
  const persistenceMode = destinationPersistenceMode(currentDestination.id)
  const destinationScopeLabel = currentDestination.scope === 'browser' ? 'This browser only' : currentDestination.scope === 'deployment' ? 'Entire deployment' : currentDestination.scope === 'domain' ? `Domain: ${activeDomain?.name || 'Select a domain'}` : `Project: ${(currentDestination.section === 'projects' ? selectedProject?.name : activeProject?.name) || 'Select a project'}`
  const [searchFocusTarget, setSearchFocusTarget] = useState<{ destination: string; control: string } | null>(null)
  const updatePrometheusTimeout = (value: string) => {
    updateCapacityDraftNumber('prometheus.timeout_seconds', value, parsed => updatePrometheus({ timeout_seconds: parsed }))
  }

  const updateOpenSearchTimeout = (value: string) => {
    updateCapacityDraftNumber('opensearch.timeout_seconds', value, parsed => updateOpenSearch({ timeout_seconds: parsed }))
  }

  const updateGrafanaTimeout = (value: string) => {
    updateCapacityDraftNumber('grafana.timeout_seconds', value, parsed => updateGrafana({ timeout_seconds: parsed }))
  }

  const handleSelectSettingField = useCallback((resolved: SelectedSettingTarget) => {
    lastRequestedJumpRef.current = null
    setSelectedFieldTarget(prev => (
      prev?.key === resolved.key && prev?.rowIndex === resolved.rowIndex ? prev : resolved
    ))
  }, [])
  const { callbackRef: settingsMainCallbackRef, elementRef: settingsMainRef } = useSettingFieldSelection(
    handleSelectSettingField,
    fieldIdPrefix,
    accessSettings ? resolveAccessFieldFromEventTarget : undefined,
  )

  const activeRightRailCollapsed = accessSettings ? accessRightRailCollapsed : rightRailCollapsed
  const toggleRightRailCollapsed = () => {
    if (accessSettings) {
      setAccessRightRailCollapsed((previous) => {
        const next = !previous
        writeStoredString(ACCESS_RIGHT_RAIL_COLLAPSED_KEY, String(next))
        return next
      })
      return
    }
    setRightRailCollapsed((previous) => {
      const next = !previous
      writeStoredString('apexload.settings.rightRailCollapsed', String(next))
      return next
    })
  }

  const focusConfiguredEntry = useCallback((entry: ConfiguredSettingEntry) => {
    const mainEl = settingsMainRef.current
    let targetEl: HTMLElement | null = null
    if (entry.domSelector && mainEl) {
      targetEl = mainEl.querySelector<HTMLElement>(entry.domSelector)
    } else if (entry.focusFieldId) {
      const domId = `${fieldIdPrefix}-${entry.focusFieldId.replace(/[^a-zA-Z0-9_-]/g, '-')}`
      targetEl = document.getElementById(domId)
    }
    const isDisabledTarget = Boolean(
      targetEl && (
        targetEl.hasAttribute('disabled')
        || ('disabled' in targetEl && Boolean((targetEl as HTMLButtonElement).disabled))
        || targetEl.getAttribute('aria-disabled') === 'true'
        || targetEl.closest('fieldset[disabled]')
      )
    )
    if (!targetEl || isDisabledTarget) {
      const titleEl = document.getElementById('settings-destination-title')
      if (titleEl) {
        if (typeof titleEl.scrollIntoView === 'function') {
          titleEl.scrollIntoView({ block: 'nearest' })
        }
        titleEl.focus()
      }
      return
    }
    let detailsAncestor = targetEl.closest('details')
    while (detailsAncestor) {
      if (!detailsAncestor.open) {
        detailsAncestor.open = true
      }
      detailsAncestor = detailsAncestor.parentElement?.closest('details') ?? null
    }
    if (typeof targetEl.scrollIntoView === 'function') {
      targetEl.scrollIntoView({ block: 'nearest' })
    }
    targetEl.focus()
  }, [fieldIdPrefix, settingsMainRef])

  useEffect(() => {
    const target = focusRequest || searchFocusTarget
    if (!target || currentDestination.id !== target.destination) return
    setMobileNavOpen(false)
    if (target.control.startsWith('field-jump:')) {
      if (
        effectiveAuthAccessLoading
        || (loading && currentDestination.scope === 'deployment')
        || (currentDestination.id === 'features' && canManageSystem && (!featureAccessSummary || featureAccessSummary.loading))
      ) {
        return
      }
      const fieldKey = target.control.slice('field-jump:'.length)
      const domSelector = fieldKey === 'features.toggle'
        ? '#settings-section-feature-access [data-setting-field="features.domain"] select, #settings-section-feature-access [data-setting-field="features.toggle"] input[type="checkbox"]'
        : fieldKey === 'project.redaction_rules'
          ? '[data-setting-field="project.redaction_rules"] .project-redaction-rule-list input, [data-setting-field="project.redaction_rules"] > .settings-inline-actions button'
          : fieldKey === 'access.governance.roles'
            ? '#settings-governance-panel-service-account-apis [data-access-roles-heading], #settings-governance-panel-service-account-apis button, #settings-governance-panel-service-account-apis a'
            : fieldKey === 'access.governance.audit'
              ? '#settings-governance-panel-recent-audit-events input[name="action"]'
              : undefined
      setSelectedFieldTarget({ key: fieldKey })
      const frame = requestAnimationFrame(() => {
        focusConfiguredEntry({
          id: fieldKey,
          key: fieldKey,
          label: fieldKey,
          destinationId: currentDestination.id,
          destinationTitle: currentDestination.title,
          focusFieldId: domSelector ? undefined : fieldKey,
          domSelector,
          valueText: '',
          unsaved: false,
          nonDefault: false,
          canJump: true,
        })
        setSearchFocusTarget(null)
        onFocusHandled?.()
      })
      return () => cancelAnimationFrame(frame)
    }
    if (target.control.startsWith('configured-jump:')) {
      if (
        effectiveAuthAccessLoading
        || (loading && currentDestination.scope === 'deployment')
        || (currentDestination.id === 'features' && canManageSystem && (!featureAccessSummary || featureAccessSummary.loading))
      ) {
        return
      }
      const jumpId = target.control.slice('configured-jump:'.length)
      const jumpEntry = lastRequestedJumpRef.current?.id === jumpId ? lastRequestedJumpRef.current : null
      if (jumpEntry) {
        setSelectedFieldTarget({ key: jumpEntry.key, rowIndex: jumpEntry.rowIndex })
      }
      const frame = requestAnimationFrame(() => {
        if (jumpEntry) {
          if (lastRequestedJumpRef.current?.id === jumpId) {
            lastRequestedJumpRef.current = null
          }
          focusConfiguredEntry(jumpEntry)
        }
        setSearchFocusTarget(null)
        onFocusHandled?.()
      })
      return () => cancelAnimationFrame(frame)
    }
    // Always defer focus to requestAnimationFrame so both drawer collapse layout and
    // parent AppShell route-focus effects complete before focusing/scrolling the target.
    const frame = requestAnimationFrame(() => {
      const control = document.getElementById(target.control)
      if (control && !control.closest('[hidden]')) {
        control.focus({ preventScroll: true })
        control.scrollIntoView?.({ block: 'center' })
        setSearchFocusTarget(null)
        onFocusHandled?.()
      }
    })
    return () => cancelAnimationFrame(frame)
  }, [
    canManageSystem,
    currentDestination.id,
    currentDestination.scope,
    currentDestination.title,
    effectiveAuthAccessLoading,
    featureAccessSummary,
    focusConfiguredEntry,
    focusRequest,
    loading,
    onFocusHandled,
    searchFocusTarget,
  ])

  const locationKey = [
    currentDestination.id,
    activeGeneralSubsection,
    activeGovernanceSubsection,
    activeCapacitySubsection,
    activeProjectSubsection,
    activeIntegrationSubsection,
  ].join('\u0000')
  const previousLocationKeyRef = useRef(locationKey)

  useEffect(() => {
    const locationChanged = previousLocationKeyRef.current !== locationKey
    previousLocationKeyRef.current = locationKey
    const activeTarget = focusRequest || searchFocusTarget
    const isActiveConfiguredJump = Boolean(
      activeTarget
      && activeTarget.destination === currentDestination.id
      && (activeTarget.control.startsWith('configured-jump:') || activeTarget.control.startsWith('field-jump:')),
    )
    if (locationChanged && !isActiveConfiguredJump) {
      setSelectedFieldTarget(null)
    }
  }, [locationKey, currentDestination.id, focusRequest, searchFocusTarget])

  const handleJumpToSetting = (entry: ConfiguredSettingEntry) => {
    if (isAccessWorkspaceView(entry.destinationId)) {
      lastRequestedJumpRef.current = null
      setMobileNavOpen(false)
      if (onOpenAccessView) {
        onOpenAccessView(entry.destinationId)
      } else if (entry.destinationId === 'accounts' && onOpenServiceAccounts) {
        onOpenServiceAccounts()
      } else {
        onNavigate?.('access')
      }
      return
    }
    if (entry.destinationId === currentDestination.id) {
      lastRequestedJumpRef.current = null
      setMobileNavOpen(false)
      setSelectedFieldTarget({ key: entry.key, rowIndex: entry.rowIndex })
      window.requestAnimationFrame(() => {
        focusConfiguredEntry(entry)
      })
      return
    }
    lastRequestedJumpRef.current = entry
    selectDestination(entry.destinationId, { preserveDraft: true, jumpControl: `configured-jump:${entry.id}` })
  }

  const rightRailAccessText = currentDestination.id === 'database'
    ? (canManageSystem ? 'Read only (system admin)' : 'System administrators only')
    : currentDestination.scope === 'browser'
    ? 'Saved per user in this browser'
    : currentDestination.scope === 'domain'
      ? (canManageDomains ? 'Editable (domain manager)' : 'Read-only (domain manager required)')
      : currentDestination.scope === 'project'
        ? (canManageProjects ? 'Editable (project manager)' : 'Read-only (project manager required)')
        : (canManageSystem ? 'Editable (system admin)' : 'Read-only (system admin required)')

  const selectDestination = (id: string, options?: { preserveDraft?: boolean; jumpControl?: string }) => {
    if (!options?.jumpControl) {
      lastRequestedJumpRef.current = null
    }
    const wasMobileNavOpen = mobileNavOpen
    const control = settingsSearchControl(id, navigationSearch)
    if (wasMobileNavOpen && id === currentDestination.id && !resourceIdProp && !control) {
      setMobileNavOpen(false)
      if (!options?.jumpControl) {
        setSearchFocusTarget({ destination: id, control: 'settings-destination-title' })
      }
      return
    }
    const focusControl = options?.jumpControl || control || (wasMobileNavOpen ? 'settings-destination-title' : undefined)
    if (onDestinationChange) {
      // Wait for navigation confirmation when a dirty guard is active so closing the
      // drawer does not hide the trigger element before UnsavedChangesModal captures focus.
      if (wasMobileNavOpen && !hasDirtyGuard()) setMobileNavOpen(false)
      onDestinationChange(id, focusControl, options?.preserveDraft ? { preserveDraft: true } : undefined)
    } else {
      const item = settingsDestination(id)
      if (!item) return
      runGuarded(() => {
        setMobileNavOpen(false)
        setSearchFocusTarget({ destination: id, control: options?.jumpControl || control || 'settings-destination-title' })
        setActiveSection(item.section)
        if (item.section === 'general') setActiveGeneralSubsection(item.subsection as GeneralSettingsSubsectionId || 'platform')
        if (item.governance) setActiveGovernanceSubsection(item.governance as GovernanceSettingsSubsectionId)
        if (item.section === 'capacity') setActiveCapacitySubsection(item.subsection as CapacitySettingsSubsectionId || 'availability')
        if (item.section === 'projects') setActiveProjectSubsection(item.subsection as ProjectSettingsSubsectionId || 'catalog')
        if (item.section === 'integrations') setActiveIntegrationSubsection(item.subsection as IntegrationSettingsSubsectionId || 'library')
      }, ['system-settings'])
    }
  }
  const activeSectionMessages = sectionMessages[activeSection]
  const topbarSaveStatusText = persistenceMode === 'immediate'
    ? 'Saves in this browser'
    : persistenceMode === 'readonly'
      ? 'Read-only overview'
      : persistenceMode === 'panel'
        ? 'Saves in panel'
        : 'No pending changes'
  const headingPersistenceHelpText = persistenceMode === 'immediate'
    ? 'Preferences apply immediately in this browser.'
    : currentDestination.id === 'database'
      ? 'Nothing here changes data: the browser only reads, and every table view is audited.'
    : currentDestination.id === 'controllers'
      ? 'Manage registered controller execution slots, manual drains, and autoscaling thresholds in the panel below.'
    : currentDestination.id === 'entitlements'
      ? 'Entitlements reflect the active license and usage headroom for this deployment.'
    : persistenceMode === 'readonly'
      ? 'This view summarizes controller telemetry and exports on demand.'
      : persistenceMode === 'panel'
        ? 'Changes here are managed and saved directly in the panel below.'
        : 'Save pending settings commits pending configuration and policy edits listed below. Panel actions with their own Save or Create controls save independently.'
  // Pending edits with any validation issue disable both Save controls, so
  // the reason must be visible. An issue on a field that still holds its saved
  // value was raised by an edit elsewhere (switching Access Control Mode to
  // OIDC, enabling an integration), not by typing in that field, so the banner
  // names it at once. Issues on fields being edited stay deferred until blur;
  // while Save is blocked by them the page still says how many there are.
  const saveBlockedByValidation = hasUnsavedChanges && validationIssues.length > 0
  const currentDestinationIssueVisible = useCallback((issue: SettingsValidationIssue) => (
    !issue.field
    || isIssueAlwaysVisible(issue.field)
    || touchedFields[issue.field]
    || saveAttempted
    || (saveBlockedByValidation && issueFieldUnedited(issue.field, settings, savedSettings, capacityFieldDrafts))
  ), [capacityFieldDrafts, saveAttempted, saveBlockedByValidation, savedSettings, settings, touchedFields])
  const currentDestinationAllIssues = useMemo(
    () => validationIssues.filter(issue => destinationForValidationIssue(issue).id === currentDestination.id),
    [currentDestination.id, validationIssues],
  )
  const currentDestinationIssues = useMemo(
    () => currentDestinationAllIssues.filter(currentDestinationIssueVisible),
    [currentDestinationAllIssues, currentDestinationIssueVisible],
  )
  const currentDestinationHiddenIssueCount = saveBlockedByValidation ? currentDestinationAllIssues.length - currentDestinationIssues.length : 0
  const otherDestinationIssueGroups = useMemo(() => {
    const grouped = new Map<string, { destinationId: string; title: string; count: number }>()
    validationIssues.forEach(issue => {
      const target = destinationForValidationIssue(issue)
      if (target.id === currentDestination.id) return
      const existing = grouped.get(target.id)
      if (existing) {
        existing.count += 1
      } else {
        grouped.set(target.id, { destinationId: target.id, title: target.title, count: 1 })
      }
    })
    return Array.from(grouped.values())
  }, [currentDestination.id, validationIssues])
  const settingsTopbarContribution = useMemo(() => ({
    id: 'settings-page',
    title: accessSettings ? 'Access' : 'Settings',
    controls: <>
      <span className="ux-save-status settings-scope-status">Applies to: {destinationScopeLabel}</span>
      {!hasAnyUnsavedChanges && <span className="ux-save-status" role="status">{topbarSaveStatusText}</span>}
    </>,
    primaryActions: [
      {
        id: 'save-settings',
        hidden: !hasAnyUnsavedChanges,
        label: hasAnyUnsavedChanges ? 'Save pending settings' : 'No pending settings',
        compactLabel: hasAnyUnsavedChanges ? 'Save pending' : 'No changes',
        onClick: () => { void saveAllSettingsChangesRef.current() },
        disabled: !canSaveAllSettingsChanges,
        tone: hasAnyUnsavedChanges ? 'primary' as const : 'secondary' as const,
        title: canSaveAllSettingsChanges
          ? 'Save settings changes'
          : validationErrors.length
            ? `Fix ${validationErrors.length} validation issue${validationErrors.length === 1 ? '' : 's'} before saving`
            : 'Settings are already saved or cannot be saved',
      },
    ],
    secondaryActions: [
      {
        id: 'discard-settings',
        label: 'Discard Changes',
        compactLabel: 'Discard',
        onClick: () => discardAllSettingsChangesRef.current(),
        disabled: settingsMutationBusy || authorityWritesHeld,
        hidden: !hasAnyUnsavedChanges,
        tone: 'secondary' as const,
      },
    ],
    priority: 20,
  }), [accessSettings, authorityWritesHeld, canSaveAllSettingsChanges, destinationScopeLabel, hasAnyUnsavedChanges, settingsMutationBusy, topbarSaveStatusText, validationErrors.length])

  useTopbarContribution(settingsTopbarContribution)
  const settingsRoot = useCallback((element: HTMLDivElement | null) => {
    element?.toggleAttribute('inert', authorityWritesHeld)
  }, [authorityWritesHeld])
  useLayoutEffect(() => {
    if (!authorityWritesHeld) return
    setConfirmDeleteDomain(null)
    setConfirmDeleteProject(null)
    setConfirmDeleteApp(false)
    setConfirmDeleteRelease(null)
    setConfirmArchiveRelease(null)
    setConfirmApplyRetention(false)
    setConfirmingResetAll(false)
  }, [authorityWritesHeld])

  return (
    <>
      {authorityAccessError && !authorityRefreshPending && (
        <div className="settings-error-inline" role="alert">
          <span>Settings access could not be verified.</span>
          <button className="btn btn-sm btn-secondary" type="button" onClick={() => setAuthorityRetry(retry => retry + 1)}>
            Retry access check
          </button>
        </div>
      )}
    <div ref={settingsRoot} aria-busy={authorityWritesHeld || undefined} className={`page settings-page ${onDestinationChange ? 'settings-workspace' : ''}`}>
      <div className="page-header">
        <div>
          <h2>{accessSettings ? 'Access' : 'Settings'}</h2>
          <p className="page-subtitle">
            {accessSettings
              ? 'Users, automation keys, and activity across domains and projects.'
              : 'Configuration, thresholds, and integrations'}
          </p>
          {scopeBreadcrumb.length > 0 && (
            <p className="page-subtitle settings-scope-breadcrumb" data-testid="settings-scope-breadcrumb">
              <span className="settings-scope-breadcrumb-label">Scope:</span>
              {scopeBreadcrumb.map((name, index) => (
                <span key={`${name}-${index}`}>
                  {index > 0 && <span aria-hidden="true"> › </span>}
                  {name}
                </span>
              ))}
            </p>
          )}
        </div>
      </div>

      {/* Narrow viewports collapse Settings sections behind an accessible disclosure toggle. */}
      <div className={`settings-tabbed-layout has-settings-right-rail${activeRightRailCollapsed ? ' right-rail-collapsed' : ''}`}>
        {accessSettings && (
          <AccessNavigation
            currentSetting={destinationId}
            currentHash={currentHash}
            counts={accessCounts}
            canAccessSecurityPolicies={canViewSecurityPolicies}
            canViewPeople={canViewPeopleInNav}
            canUseUsers={canUseUsers}
            canManageServiceAccounts={canManageServiceAccounts}
            canViewUserActivity={canViewUserActivity}
            canManageDomainFeatures={!effectiveAuthAccessLoading && canManageSystem}
            canViewAudit={!effectiveAuthAccessLoading && canViewAudit}
          />
        )}
        <button
          type="button"
          hidden={accessSettings}
          className="btn btn-secondary settings-browse-button"
          aria-expanded={mobileNavOpen}
          aria-controls="settings-task-navigation"
          aria-label={mobileNavOpen ? 'Collapse Settings navigation' : 'Expand Settings navigation'}
          onClick={() => setMobileNavOpen(open => !open)}
        >
          <span>{currentDestination.title}</span>
          <span aria-hidden="true">{mobileNavOpen ? 'Hide sections' : 'All sections'}</span>
        </button>
        <nav ref={settingsNavRef} hidden={accessSettings} id="settings-task-navigation" className={`settings-task-navigation${mobileNavOpen ? ' is-open' : ''}`} aria-label="Settings sections">
          <label className="settings-navigation-search">Find settings<input className="settings-input" type="search" autoComplete="off" value={navigationSearch} onChange={event => setNavigationSearch(event.target.value)} placeholder="Search connections, policies…" /></label>
          {navigationSearch.trim() ? (
            <>
              {(() => {
                const canSearchDestination = (item: (typeof SETTINGS_DESTINATIONS)[number]) => {
                  if (item.id === 'features' || item.id === 'database' || item.id === 'controllers') return canManageSystem
                  if (item.id === 'audit') return canViewAudit || canViewUserActivity
                  if (settingsOwner(item.id) === 'access') return effectiveAuthAccessLoading || canViewSecurityPolicies
                  return true
                }
                const matchingDestinations = SETTINGS_DESTINATIONS.filter(item => canSearchDestination(item) && matchesSettingsSearch(item, navigationSearch))
                return (
                  <>
                    {Array.from(new Set(SETTINGS_DESTINATIONS.map(item => item.group))).map(group => {
                      const entries = matchingDestinations.filter(item => item.group === group)
                      return entries.length ? <div key={group}><h3>{group}</h3>{entries.map(item => <button type="button" key={item.id} aria-current={currentDestination.id === item.id ? 'page' : undefined} onClick={() => selectDestination(item.id)}>{item.title}{settingsOwner(item.id) !== 'settings' && <span className="settings-nav-elsewhere">{settingsOwner(item.id) === 'access' ? 'Opens Access' : 'Opens Shared assets'}</span>}{(() => {
                        const count = settingsIssuesForDestination(validationIssues, item).length
                        return count ? <span className="settings-nav-issue-count" aria-label={`${count} validation issue${count === 1 ? '' : 's'}`}>{count}</span> : null
                      })()}</button>)}</div> : null
                    })}
                    {matchingDestinations.length === 0 && <p role="status">No settings match.</p>}
                  </>
                )
              })()}
            </>
          ) : (
            <>
              {SETTINGS_RAIL_GROUPS.filter(group => effectiveAuthAccessLoading || canManageSystem || !DEPLOYMENT_READONLY_RAIL_GROUPS.has(group)).map(group => {
                const entries = SETTINGS_DESTINATIONS.filter(item => item.group === group && settingsOwner(item.id) === 'settings' && ((item.id !== 'database' && item.id !== 'controllers') || canManageSystem))
                return entries.length ? <div key={group}><h3>{group}</h3>{entries.map(item => <button type="button" key={item.id} aria-current={currentDestination.id === item.id ? 'page' : undefined} onClick={() => selectDestination(item.id)}>{item.title}{(() => {
                  const count = settingsIssuesForDestination(validationIssues, item).length
                  return count ? <span className="settings-nav-issue-count" aria-label={`${count} validation issue${count === 1 ? '' : 's'}`}>{count}</span> : null
                })()}</button>)}</div> : null
              })}
              {!effectiveAuthAccessLoading && !canManageSystem && (
                <details
                  className="settings-readonly-groups"
                  open={readonlyGroupsOpen}
                  onToggle={event => setReadonlyGroupsOpen(event.currentTarget.open)}
                >
                  <summary>Deployment defaults (view only)</summary>
                  {SETTINGS_RAIL_GROUPS.filter(group => DEPLOYMENT_READONLY_RAIL_GROUPS.has(group)).map(group => {
                    const entries = SETTINGS_DESTINATIONS.filter(item => item.group === group && settingsOwner(item.id) === 'settings' && ((item.id !== 'database' && item.id !== 'controllers') || canManageSystem))
                    return entries.length ? <div key={group}><h3>{group}</h3>{entries.map(item => <button type="button" key={item.id} aria-current={currentDestination.id === item.id ? 'page' : undefined} onClick={() => selectDestination(item.id)}>{item.title}{(() => {
                      const count = settingsIssuesForDestination(validationIssues, item).length
                      return count ? <span className="settings-nav-issue-count" aria-label={`${count} validation issue${count === 1 ? '' : 's'}`}>{count}</span> : null
                    })()}</button>)}</div> : null
                  })}
                </details>
              )}
              <div className="settings-nav-related">
                <h3>Related workspaces</h3>
                {(effectiveAuthAccessLoading || canViewSecurityPolicies || canViewAudit || canViewPeopleInNav) && (
                  <button
                    type="button"
                    disabled={effectiveAuthAccessLoading}
                    onClick={() => {
                      if (effectiveAuthAccessLoading) return
                      if (canManageSystem) {
                        selectDestination('authentication')
                      } else if (canManageProjects) {
                        selectDestination('redaction')
                      } else if (canManageDomains) {
                        selectDestination('roles')
                      } else if (canViewAudit) {
                        selectDestination('audit')
                      } else {
                        setMobileNavOpen(false)
                        const targetView: AccessView = canUseUsers
                          ? 'users'
                          : canManageServiceAccounts
                            ? 'accounts'
                            : 'events'
                        if (onOpenAccessView) {
                          onOpenAccessView(targetView)
                        } else if (targetView === 'accounts' && onOpenServiceAccounts) {
                          onOpenServiceAccounts()
                        } else if (onNavigate) {
                          onNavigate('access')
                        } else if (canViewUserActivity) {
                          selectDestination('audit')
                        }
                      }
                    }}
                  >
                    Access &amp; Security<span className="settings-nav-elsewhere">Opens Access</span>
                  </button>
                )}
                <button type="button" onClick={() => selectDestination('test-data')}>
                  Shared assets<span className="settings-nav-elsewhere">Opens Shared assets</span>
                </button>
              </div>
            </>
          )}
        </nav>
        <div ref={settingsMainCallbackRef} className="settings-main">
          <header className="settings-task-heading"><p>{currentDestination.group}</p><h2 id="settings-destination-title" tabIndex={-1}>{currentDestination.title}</h2><p>Applies to: {destinationScopeLabel}</p><p className="setting-desc">{headingPersistenceHelpText}</p>{hasAnyUnsavedChanges && <p role="status">Pending: {[
        hasUnsavedChanges ? 'deployment configuration' : '',
        domainHasUnsavedChanges ? `domain settings for ${selectedDomain?.name || 'selected domain'}` : '',
        (projectHasUnsavedChanges || poolQuotaDraftDirty) ? `governance for ${selectedProject?.name || 'selected project'}` : '',
        featureAccessDirty ? 'feature access' : '',
      ].filter(Boolean).join('; ') || 'resource edits — review the editor’s save controls'}</p>}</header>
          {!effectiveAuthAccessLoading && !canManageSystem && currentDestination.scope === 'deployment' && (
            canReadSystemSettings ? (
              <p className="settings-notice" role="status">Read-only view: Current session can view deployment settings but cannot save global configuration changes.</p>
            ) : (
              <p className="settings-notice" role="status">Restricted view: Global settings read permission is required to inspect saved deployment configuration; only runtime session and permitted governance data are shown.</p>
            )
          )}
          {hasUnsavedChanges && <section aria-label="Pending deployment edits" className="settings-subsection"><h3>Deployment configuration changes</h3><ul>{[...new Set([...changedSettingsFields(savedSettings, settings), ...Object.keys(capacityFieldDrafts).filter(field => capacityFieldDrafts[field] !== settingsDraftFieldValue(savedSettings, field)).map(field => field.replace(/_/g, ' ').replace(/\./g, ' › '))])].map(field => <li key={field}>{field}</li>)}</ul><button className="btn btn-primary" type="button" disabled={!canSave} onClick={() => void saveSettings()}>Save deployment changes</button> <button className="btn btn-secondary" type="button" disabled={settingsMutationBusy} onClick={discardChanges}>Cancel deployment changes</button></section>}
          {domainHasUnsavedChanges && <section aria-label="Pending domain edits" className="settings-subsection"><h3>Domain: {selectedDomain?.name}</h3><p>Changed fields: {[domainDraftName.trim() !== selectedDomain?.name && 'name', domainDraftDescription.trim() !== (selectedDomain?.description || '') && 'description'].filter(Boolean).join(', ')}</p><button className="btn btn-primary" type="button" disabled={!canManageDomains || !!domainDraftValidationError || settingsMutationBusy || policySaving} onClick={() => void saveDomain()}>Save domain changes</button> <button className="btn btn-secondary" type="button" disabled={settingsMutationBusy || policySaving} onClick={discardDomainChanges}>Cancel domain changes</button></section>}
          {projectHasUnsavedChanges && <section aria-label="Pending project edits" className="settings-subsection"><h3>Project: {selectedProject?.name}</h3><p>Changed fields: {projectChangedFields.join(', ')}</p><button className="btn btn-primary" type="button" disabled={!canManageProjects || !!projectDraftValidationError || settingsMutationBusy || policySaving} onClick={() => void saveProjectCompliance()}>Save project changes</button> <button className="btn btn-secondary" type="button" disabled={settingsMutationBusy || policySaving} onClick={discardProjectChanges}>Cancel project changes</button></section>}
          {currentDestination.group === 'Infrastructure' && canManageSystem && <InfrastructureSetupGuide />}
          {currentDestination.id === 'allocations' && <CapacityCommitments reservations={savedSettings.capacity_planning.reservations || []} projectId={activeProject?.id} projects={installationProjects} pools={fleetPools || []} />}
          <ReturnBanner returnTo={returnTo} owner={accessSettings ? 'access' : 'settings'} />
          {currentDestination.id === 'preferences' && <section aria-label="Personal preferences"><PersonalSettings theme={theme} onThemeChange={onThemeChange} authStatus={authStatus} /></section>}
          {destination?.resource && <section className="settings-resource-editor">
            {destination.resource !== 'database' && destination.resource !== 'controllers' && !returnTo && <button type="button" className="btn btn-secondary" onClick={() => onNavigate?.('fleet')}>Return to Fleet monitoring</button>}
            {destination.resource === 'cloud' && <ComputeInfrastructureCard canManage={canManageSystem} />}
            {destination.resource === 'clusters' && <ClustersCard resourceId={resourceId} canManage={canManageSystem} />}
            {destination.resource === 'pools' && <FleetPoolsCard resourceId={resourceId} canManage={canManageSystem} />}
            {destination.resource === 'allocation' && <PoolAllocationCard resourceId={resourceId} canManage={canManageSystem} />}
            {destination.resource === 'generators' && <FleetGeneratorsCard canManage={canManageSystem} />}
            {destination.resource === 'controllers' && (
              <LazyLoadBoundary title="The controllers view could not be loaded.">
                <Suspense fallback={<p className="settings-notice" role="status">Loading controller instances…</p>}>
                  <ControllersPage canManage={!effectiveAuthAccessLoading && canManageSystem} />
                </Suspense>
              </LazyLoadBoundary>
            )}
            {/* The open table is written to the address without a navigation: it is a view of a read-only page, not a new history step, and must not trip the unsaved-settings guard. */}
            {destination.resource === 'database' && (
              <LazyLoadBoundary title="The database browser view could not be loaded.">
                <Suspense fallback={<p className="settings-notice" role="status">Loading the database browser…</p>}>
                  <DatabaseBrowserPage
                    canManage={!effectiveAuthAccessLoading && canManageSystem}
                    initialTable={resourceId}
                    onTableChange={table => window.history.replaceState(window.history.state, '', settingsHref('database', window.location.hash, table))}
                    onDetailSlotChange={handleDatabaseDetailSlotChange}
                    onDetailOpen={handleDatabaseDetailOpen}
                  />
                </Suspense>
              </LazyLoadBoundary>
            )}
          </section>}
          {loading && <p className="settings-notice" role="status" aria-live="polite">Loading settings…</p>}
          {activeSectionMessages.notices.map(msg => (
            <p key={msg} className="settings-notice" role="status" aria-live="polite">{msg}</p>
          ))}
          {activeSectionMessages.errors.map(msg => (
            <p key={msg} className="settings-error-inline" role="alert">{msg}</p>
          ))}
          {loadFailed && !loading && (
            <div className="settings-inline-actions">
              <button className="btn btn-secondary" type="button" disabled={settingsMutationBusy} onClick={() => { void loadSettings() }}>
                Retry Loading Settings
              </button>
            </div>
          )}
          {saveRecovery === 'reload' && (
            <div className="settings-inline-actions">
              <button className="btn btn-secondary" type="button" disabled={settingsMutationBusy} onClick={() => { void loadSettings() }}>
                Reload Settings
              </button>
            </div>
          )}
          {currentDestinationHiddenIssueCount > 0 && (
            <p className="settings-inline-actions setting-desc" role="status">
              Save is blocked by {currentDestinationHiddenIssueCount} {currentDestinationIssues.length > 0 ? 'more ' : ''}issue{currentDestinationHiddenIssueCount === 1 ? '' : 's'} on this page.
              <button className="btn btn-ghost btn-sm" type="button" onClick={() => setSaveAttempted(true)}>Show issues</button>
            </p>
          )}
          {(currentDestinationIssues.length > 0 || otherDestinationIssueGroups.length > 0) && (
            <div className="settings-errors" role="alert">
              {currentDestinationIssues.map(issue => (
                <p key={`${issue.field ?? ''}${issue.message}`}>{issue.message}</p>
              ))}
              {otherDestinationIssueGroups.map(group => (
                <p key={group.destinationId} className="settings-inline-actions settings-errors-elsewhere">
                  {group.count} issue{group.count === 1 ? '' : 's'} in {group.title}
                  <button
                    className="btn btn-ghost btn-sm"
                    type="button"
                    onClick={() => {
                      const groupFields = validationIssues
                        .filter(issue => destinationForValidationIssue(issue).id === group.destinationId && issue.field)
                        .map(issue => issue.field!)
                      if (groupFields.length > 0) {
                        setTouchedFields(prev => ({
                          ...prev,
                          ...Object.fromEntries(groupFields.map(field => [field, true])),
                        }))
                      }
                      selectDestination(group.destinationId, { preserveDraft: true })
                    }}
                  >
                    Review
                  </button>
                </p>
              ))}
            </div>
          )}

          <div className="settings-grid" hidden={Boolean(destination?.resource) || currentDestination.id === 'preferences'}>
        <div
          id="settings-section-general"
          className={sectionClass}
          hidden={activeSection !== 'general'}
          style={{ order: getSectionOrder('general') }}
        >
          <div className="settings-fieldset">
          <div className="settings-subsection-layout">
            <TabList className="settings-subnav" role="tablist" onKeyDown={handleTabKey} aria-label="General settings categories">
              {GENERAL_SETTINGS_SUBSECTIONS.map(subsection => (
                <button
                  key={subsection.id}
                  id={`settings-general-tab-${subsection.id}`}
                  type="button"
                  role="tab"
                  tabIndex={activeGeneralSubsection === subsection.id ? 0 : -1}
                  aria-selected={activeGeneralSubsection === subsection.id}
                  aria-controls={`settings-general-panel-${subsection.id}`}
                  className={`settings-subnav-item ${activeGeneralSubsection === subsection.id ? 'active' : ''}`}
                  onClick={() => {
                    if (onDestinationChange) {
                      const match = subsection.id === 'governance'
                        ? SETTINGS_DESTINATIONS.find(item => item.governance === activeGovernanceSubsection)
                        : SETTINGS_DESTINATIONS.find(item => item.section === 'general' && item.subsection === subsection.id && !item.resource && item.scope !== 'browser')
                      if (match) {
                        selectDestination(match.id)
                        return
                      }
                    }
                    setActiveGeneralSubsection(subsection.id)
                  }}
                >
                  <span className="settings-subnav-label">{subsection.title}</span>
                  <span className="settings-subnav-meta">{generalSubsectionSummaries[subsection.id]}</span>
                </button>
              ))}
            </TabList>

            <section
              id="settings-general-panel-platform"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-general-tab-platform"
              hidden={activeGeneralSubsection !== 'platform'}
            >
              <fieldset className="settings-fieldset" disabled={formDisabled} aria-label="Platform settings controls">
              <div className="settings-group">
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('general.api_endpoint')}>API Endpoint <span className="settings-restart-badge">Restart required</span></label>
                <span id={fieldDescId('general.api_endpoint')} className="setting-desc">Controller API server address. Changes take effect after restarting the controller.</span>
              </div>
              <input id={fieldDomId('general.api_endpoint')} {...fieldAccessibility('general.api_endpoint', fieldDescId('general.api_endpoint'))} aria-label="API Endpoint"
                className="settings-input cell-mono"
                value={settings.general.api_endpoint}
                onChange={(e) => updateGeneral('api_endpoint', e.target.value)}
                placeholder=":8080"
              />
              {renderFieldIssues('general.api_endpoint')}
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('general.max_concurrent_tests')}>Max Concurrent Tests</label>
                <span id={fieldDescId('general.max_concurrent_tests')} className="setting-desc">Maximum tests running simultaneously</span>
              </div>
              <input
                id={fieldDomId('general.max_concurrent_tests')}
                {...fieldAccessibility('general.max_concurrent_tests', fieldDescId('general.max_concurrent_tests'))}
                className="settings-input settings-input-number"
                inputMode="numeric"
                aria-label="Max Concurrent Tests"
                value={capacityFieldDrafts['general.max_concurrent_tests'] ?? String(settings.general.max_concurrent_tests)}
                onChange={(e) => updateGeneralNumeric('max_concurrent_tests', e.target.value)}
              />
              {renderFieldIssues('general.max_concurrent_tests')}
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('general.metrics_interval_seconds')}>Metrics Interval (seconds)</label>
                <span id={fieldDescId('general.metrics_interval_seconds')} className="setting-desc">How often metrics are broadcast via WebSocket</span>
              </div>
              <input
                id={fieldDomId('general.metrics_interval_seconds')}
                {...fieldAccessibility('general.metrics_interval_seconds', fieldDescId('general.metrics_interval_seconds'))}
                className="settings-input settings-input-number"
                inputMode="numeric"
                aria-label="Metrics Interval (seconds)"
                value={capacityFieldDrafts['general.metrics_interval_seconds'] ?? String(settings.general.metrics_interval_seconds)}
                onChange={(e) => updateGeneralNumeric('metrics_interval_seconds', e.target.value)}
              />
              {renderFieldIssues('general.metrics_interval_seconds')}
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('general.usage_snapshot_interval_seconds')}>Usage Snapshot Cadence (seconds)</label>
                <span id={fieldDescId('general.usage_snapshot_interval_seconds')} className="setting-desc">Optional wall-clock cadence for durable usage accounting snapshots. Use 0 to disable scheduled capture.</span>
              </div>
              <input
                id={fieldDomId('general.usage_snapshot_interval_seconds')}
                {...fieldAccessibility('general.usage_snapshot_interval_seconds', fieldDescId('general.usage_snapshot_interval_seconds'))}
                className="settings-input settings-input-number"
                inputMode="numeric"
                aria-label="Usage Snapshot Cadence (seconds)"
                value={capacityFieldDrafts['general.usage_snapshot_interval_seconds'] ?? String(settings.general.usage_snapshot_interval_seconds ?? 0)}
                onChange={(e) => updateGeneralNumeric('usage_snapshot_interval_seconds', e.target.value)}
              />
              {renderFieldIssues('general.usage_snapshot_interval_seconds')}
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('client_app.availability')}>Desktop Client Promotion</label>
                <span id={fieldDescId('client_app.availability')} className="setting-desc">Controls whether the hosted browser UI promotes the optional desktop workspace. Authorized API access is still governed by RBAC.</span>
              </div>
              <label className="settings-checkbox-label">
                <input id={fieldDomId('client_app.availability')} aria-describedby={fieldDescId('client_app.availability')} aria-label="Desktop Client Promotion"
                  type="checkbox"
                  checked={settings.client_app.availability === 'enabled'}
                  onChange={event => updateClientApp(event.target.checked ? 'enabled' : 'disabled')}
                  disabled={!canManageSystem}
                />
                <span>Enabled</span>
              </label>
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('client_downloads.enabled')}>Client Software Downloads</label>
                <span id={fieldDescId('client_downloads.enabled')} className="setting-desc">Controls whether the dashboard offers the “Download client” menu (Recording Agent and desktop app). When disabled, the menu is hidden and the download endpoints are refused.</span>
              </div>
              <label className="settings-checkbox-label">
                <input id={fieldDomId('client_downloads.enabled')} aria-describedby={fieldDescId('client_downloads.enabled')} aria-label="Client Software Downloads"
                  type="checkbox"
                  checked={settings.client_downloads.enabled}
                  onChange={event => updateClientDownloads(event.target.checked)}
                  disabled={!canManageSystem}
                />
                <span>Enabled</span>
              </label>
            </div>
              </div>
              </fieldset>
            </section>

            <section
              id="settings-general-panel-usage"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-general-tab-usage"
              hidden={activeGeneralSubsection !== 'usage'}
            >
              <div className="settings-group">
            <div className="settings-subsection">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">Usage Accounting</span>
                  <span className="setting-desc">Current project chargeback rollup plus durable snapshots for governance review.</span>
                </div>
                <strong>{usageAccounting ? usageAccounting.totals.run_count : '-'}</strong>
              </div>
              <div className="new-test-summary-grid">
                <div><span>VUser seconds</span><strong>{usageAccounting ? usageAccounting.totals.vuser_seconds.toLocaleString() : '—'}</strong></div>
                <div><span>Duration</span><strong>{usageAccounting ? formatDurationSeconds(usageAccounting.totals.duration_seconds) : '-'}</strong></div>
                <div><span>Archive Bytes</span><strong>{usageAccounting ? formatBytes(usageAccounting.totals.archive_bytes) : '-'}</strong></div>
                <div><span>Status Counts</span><strong>{usageAccounting ? formatStatusCounts(usageAccounting.totals.status_counts) : '-'}</strong></div>
              </div>
              <div className="settings-inline-actions">
                <button className="btn btn-secondary" type="button" onClick={refreshUsageAccounting}>
                  Refresh Usage
                </button>
                <button className="btn btn-secondary" type="button" onClick={captureUsageSnapshot} disabled={formDisabled}>
                  Capture Snapshot
                </button>
                <button className="btn btn-secondary" type="button" onClick={exportUsageAccounting}>
                  Export usage CSV
                </button>
              </div>
              {usageActionMessage && <p className="settings-notice" role="status" aria-live="polite">{usageActionMessage}</p>}
              {usageActionError && <p className="settings-error-inline" role="alert">{usageActionError}</p>}
              <div className="settings-release-list">
                {usageSnapshots.slice(0, 5).map(snapshot => (
                  <div key={snapshot.id} className="settings-release-row">
                    <div className="settings-release-main">
                      {/* Named by scope and capture time; the snapshot ID stays available for support. */}
                      <span>{snapshot.project_id ? (projects.find(project => project.id === snapshot.project_id) || (activeProject?.id === snapshot.project_id ? activeProject : null))?.name || 'Project not available' : 'All projects'} · {formatDateTime(snapshot.created_at)}</span>
                      <small>{snapshot.usage.totals.run_count.toLocaleString()} run{snapshot.usage.totals.run_count === 1 ? '' : 's'} · {snapshot.usage.totals.vuser_seconds.toLocaleString()} VUser seconds</small>
                      <details className="settings-snapshot-id"><summary>Snapshot details</summary><small>Snapshot ID <code>{snapshot.id}</code>{snapshot.project_id ? <> · Project ID <code>{snapshot.project_id}</code></> : null}</small></details>
                    </div>
                    <span className="setting-value">{formatBytes(snapshot.usage.totals.archive_bytes)}</span>
                  </div>
                ))}
                {usageSnapshots.length === 0 && <p className="new-test-inline-note">No usage snapshots captured yet.</p>}
              </div>
            </div>
            {activeSection === 'general' && activeGeneralSubsection === 'usage' && <EntitlementHeadroom />}
              </div>
            </section>

            <section
              id="settings-general-panel-entitlements"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-general-tab-entitlements"
              hidden={activeGeneralSubsection !== 'entitlements'}
            >
              <div className="settings-group">
                <div className="settings-subsection">
                  <div className="settings-manager-summary">
                    <div>
                      <span className="setting-label">Entitlements</span>
                      <span className="setting-desc">Edition, enabled protocol bundles, operational limits, and current consumption.</span>
                    </div>
                  </div>
                  {activeSection === 'general' && activeGeneralSubsection === 'entitlements' && <EntitlementsPanel />}
                </div>
              </div>
            </section>

            <section
              id="settings-general-panel-authentication"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-general-tab-authentication"
              hidden={activeGeneralSubsection !== 'authentication'}
            >
              <fieldset className="settings-fieldset" disabled={formDisabled} aria-label="Authentication settings controls">
              <div className="settings-group">
            <div className="settings-subsection">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">Access Control</span>
                  <span className="setting-desc">Choose open development access, non-production local test personas, trusted headers, or native OIDC. Service-account API keys remain available for automation.</span>
                </div>
                <strong>
                  {hasReadableSystemSettings
                    ? `${authDiagnosticsStale ? 'Draft: ' : 'Saved: '}${formatAuthMode(settings.auth.mode)}`
                    : (activeAuthMode ? `Active: ${formatAuthMode(activeAuthMode)}` : 'Restricted')}
                </strong>
              </div>
              <div className="setting-row">
                <div className="setting-info">
                  <label className="setting-label" htmlFor={fieldDomId('auth.mode')}>Access Control Mode <span className="settings-restart-badge">Restart required</span></label>
                  <span id={fieldDescId('auth.mode')} className="setting-desc">Dev Bypass remains the default. Local Test Login enables four database-backed personas and is rejected in production posture. Changes take effect after restarting the controller.</span>
                </div>
                <select id={fieldDomId('auth.mode')} aria-describedby={fieldDescId('auth.mode')} aria-label="Access Control Mode"
                  className="settings-input"
                  value={!effectiveAuthAccessLoading && !canReadSystemSettings ? (activeAuthMode || '') : settings.auth.mode}
                  onChange={(e) => updateAuth('mode', e.target.value as DashboardSystemSettings['auth']['mode'])}
                >
                  {!effectiveAuthAccessLoading && !canReadSystemSettings && !activeAuthMode && (
                    <option value="">Restricted</option>
                  )}
                  <option value="dev">Dev Bypass</option>
                  <option value="local">Local Test Login (non-production only)</option>
                  <option value="oidc" disabled={desktopSurface}>Native OIDC</option>
                  <option value="trusted_headers" disabled={desktopSurface}>Trusted Headers</option>
                </select>
              </div>
              {authModeRestartPending && activeAuthMode && (
                <div
                  className="settings-inline-note"
                  role="status"
                  aria-live="polite"
                  data-testid="auth-mode-restart-pending"
                >
                  <strong>Authentication restart pending.</strong>{' '}
                  Saved mode: {formatAuthMode(savedAuthMode)}. Active runtime mode: {formatAuthMode(activeAuthMode)}. Restart the controller to activate the saved mode.
                </div>
              )}
              {desktopSurface && (
                <div className="settings-inline-note" role="note">
                  Local Test Login and Dev Bypass work in the embedded desktop workspace. Native OIDC and Trusted Headers must be used from the hosted browser dashboard.
                </div>
              )}
              {(!effectiveAuthAccessLoading && !canReadSystemSettings) ? (
                <div className="setting-row">
                  <div className="setting-info">
                    <span className="setting-label">Global Settings Permission Required</span>
                    <span className="setting-desc">
                      {activeAuthMode
                        ? `Active runtime mode is ${formatAuthMode(activeAuthMode)}. Global settings read access is required to inspect saved provider configuration and diagnostics.`
                        : 'Global settings read access is required to inspect saved authentication configuration and diagnostics.'}
                    </span>
                  </div>
                </div>
              ) : (
                <>
              {settings.auth.mode === 'dev' && (
                <div className="settings-subsection">
                  <div className="settings-manager-summary">
                    <div>
                      <span className="setting-label">Development Bypass</span>
                      <span className="setting-desc">Local development bypass is active. APEX Load allows dashboard and API access without upstream identity, while still recording audit events and supporting service-account API keys for automation flows.</span>
                    </div>
                    <strong>{formatAuthStatusSummary(authStatus)}</strong>
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <span className="setting-label">Current Access</span>
                      <span className="setting-desc">All operations are currently permitted through the explicit dev-mode bypass. Switch to Trusted Headers before production use.</span>
                    </div>
                    <span className="settings-value-display">Open access for local development</span>
                  </div>
                </div>
              )}
              {settings.auth.mode === 'local' && (
                <div className="settings-subsection">
                  <div className="settings-manager-summary">
                    <div>
                      <span className="setting-label">Local Test Login</span>
                      <span className="setting-desc">Non-production-only username/password access for persona and authorization testing. Restart the controller after saving.</span>
                    </div>
                    <strong>Testing only</strong>
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <span className="setting-label">Seeded Personas</span>
                      <span className="setting-desc">Access edits are preserved across restarts. Deleted fixtures are recreated the next time Local Test Login starts.</span>
                    </div>
                    <span className="settings-value-display cell-mono">admin/admin · domainadmin/domainadmin · user/user · dev/dev</span>
                  </div>
                </div>
              )}
              {settings.auth.mode === 'trusted_headers' && (
                <>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.trusted_headers.provider_name')}>Provider Label</label>
                      <span id={fieldDescId('auth.trusted_headers.provider_name')} className="setting-desc">Optional identity provider or gateway name shown in the dashboard sign-in screen.</span>
                    </div>
                    <input id={fieldDomId('auth.trusted_headers.provider_name')} aria-describedby={fieldDescId('auth.trusted_headers.provider_name')} aria-label="Provider Label"
                      className="settings-input"
                      value={settings.auth.provider_name || ''}
                      onChange={(e) => updateAuth('provider_name', e.target.value)}
                      placeholder="Microsoft Entra ID"
                    />
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.login_url')}>Login URL</label>
                      <span id={fieldDescId('auth.login_url')} className="setting-desc">Optional upstream sign-in URL or absolute path used by the dashboard access gate.</span>
                    </div>
                    <input
                      id={fieldDomId('auth.login_url')}
                      aria-describedby={fieldDescId('auth.login_url')}
                      className="settings-input cell-mono"
                      aria-label="Trusted headers login URL"
                      value={settings.auth.login_url || ''}
                      onChange={(e) => updateAuth('login_url', e.target.value)}
                      placeholder="https://login.example.com/apexload/start"
                    />
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.trusted_proxy_cidrs')}>Trusted Proxy CIDRs</label>
                      <span id={fieldDescId('auth.trusted_proxy_cidrs')} className="setting-desc">Comma-separated proxy IP addresses or CIDRs allowed to supply identity headers.</span>
                    </div>
                    <input id={fieldDomId('auth.trusted_proxy_cidrs')} {...fieldAccessibility('auth.trusted_proxy_cidrs', fieldDescId('auth.trusted_proxy_cidrs'))} aria-label="Trusted Proxy CIDRs"
                      className="settings-input cell-mono"
                      value={(settings.auth.trusted_proxy_cidrs || []).join(', ')}
                      onChange={(e) => updateAuth('trusted_proxy_cidrs', e.target.value.split(',').map(value => value.trim()).filter(Boolean))}
                      placeholder="10.0.0.0/8, 192.0.2.10/32"
                    />
                    {renderFieldIssues('auth.trusted_proxy_cidrs')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.trusted_proxy_secret_env_var')}>Trusted Proxy Secret Environment Variable</label>
                      <span id={fieldDescId('auth.trusted_proxy_secret_env_var')} className="setting-desc">Optional environment variable holding the shared secret required from the trusted proxy.</span>
                    </div>
                    <input id={fieldDomId('auth.trusted_proxy_secret_env_var')} aria-describedby={fieldDescId('auth.trusted_proxy_secret_env_var')} aria-label="Trusted Proxy Secret Environment Variable"
                      className="settings-input cell-mono"
                      value={settings.auth.trusted_proxy_secret_env_var || ''}
                      onChange={(e) => updateAuth('trusted_proxy_secret_env_var', e.target.value)}
                      onBlur={() => markFieldsTouched('auth.trusted_proxy_cidrs')}
                      placeholder="APEXLOAD_TRUSTED_PROXY_SECRET"
                    />
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.trusted_headers.logout_url')}>Logout URL</label>
                      <span id={fieldDescId('auth.trusted_headers.logout_url')} className="setting-desc">Optional upstream sign-out URL or absolute path surfaced for future dashboard navigation.</span>
                    </div>
                    <input id={fieldDomId('auth.trusted_headers.logout_url')} aria-describedby={fieldDescId('auth.trusted_headers.logout_url')} aria-label="Logout URL"
                      className="settings-input cell-mono"
                      value={settings.auth.logout_url || ''}
                      onChange={(e) => updateAuth('logout_url', e.target.value)}
                      placeholder="/logout"
                    />
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.user_header')}>User Header</label>
                      <span id={fieldDescId('auth.user_header')} className="setting-desc">Required identity header. Missing values return 401 before the request reaches protected handlers.</span>
                    </div>
                    <input id={fieldDomId('auth.user_header')} {...fieldAccessibility('auth.user_header', fieldDescId('auth.user_header'))} aria-label="User Header"
                      className="settings-input cell-mono"
                      value={settings.auth.user_header}
                      onChange={(e) => updateAuth('user_header', e.target.value)}
                      placeholder="X-Auth-Request-User"
                    />
                    {renderFieldIssues('auth.user_header')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.name_header')}>Display name Header</label>
                      <span id={fieldDescId('auth.name_header')} className="setting-desc">Optional friendly name forwarded into the request context for future UI and audit use.</span>
                    </div>
                    <input id={fieldDomId('auth.name_header')} aria-describedby={fieldDescId('auth.name_header')} aria-label="Display name Header"
                      className="settings-input cell-mono"
                      value={settings.auth.name_header}
                      onChange={(e) => updateAuth('name_header', e.target.value)}
                      placeholder="X-Auth-Request-Name"
                    />
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.email_header')}>Email Header</label>
                      <span id={fieldDescId('auth.email_header')} className="setting-desc">Optional email address from the upstream identity provider.</span>
                    </div>
                    <input id={fieldDomId('auth.email_header')} aria-describedby={fieldDescId('auth.email_header')} aria-label="Email Header"
                      className="settings-input cell-mono"
                      value={settings.auth.email_header}
                      onChange={(e) => updateAuth('email_header', e.target.value)}
                      placeholder="X-Auth-Request-Email"
                    />
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.roles_header')}>Global Roles Header</label>
                      <span id={fieldDescId('auth.roles_header')} className="setting-desc">Comma or pipe-delimited roles such as viewer, editor, project_admin, or system_admin.</span>
                    </div>
                    <input id={fieldDomId('auth.roles_header')} {...fieldAccessibility('auth.roles_header', fieldDescId('auth.roles_header'))} aria-label="Global Roles Header"
                      className="settings-input cell-mono"
                      value={settings.auth.roles_header}
                      onChange={(e) => updateAuth('roles_header', e.target.value)}
                      placeholder="X-APEXLoad-Roles"
                    />
                    {renderFieldIssues('auth.roles_header')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.project_roles_header')}>Project Roles Header</label>
                      <span id={fieldDescId('auth.project_roles_header')} className="setting-desc">Project-scoped assignments in the form project-id=viewer|editor;other-project=project_admin.</span>
                    </div>
                    <input id={fieldDomId('auth.project_roles_header')} aria-describedby={fieldDescId('auth.project_roles_header')} aria-label="Project Roles Header"
                      className="settings-input cell-mono"
                      value={settings.auth.project_roles_header}
                      onChange={(e) => updateAuth('project_roles_header', e.target.value)}
                      onBlur={() => markFieldsTouched('auth.roles_header')}
                      placeholder="X-APEXLoad-Project-Roles"
                    />
                  </div>
                  <div className="settings-subsection">
                    <div className="settings-manager-summary">
                      <div>
                        <span className="setting-label">Microsoft Entra ID Gateway Contract</span>
                        <span className="setting-desc">Use your Entra-backed ingress or reverse proxy to translate identity claims into the headers APEX Load evaluates for RBAC.</span>
                      </div>
                      <strong>{settings.auth.provider_name?.trim() || 'Microsoft Entra ID'}</strong>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Required Subject Header</span>
                        <span className="setting-desc">Stable user identifier forwarded on every authenticated request.</span>
                      </div>
                      <span className="settings-value-display cell-mono">{formatHeaderContractValue(settings.auth.user_header)}</span>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Optional Identity Headers</span>
                        <span className="setting-desc">Friendly display data forwarded from Entra claims when available.</span>
                      </div>
                      <span className="settings-value-display cell-mono">{formatHeaderContractValue(settings.auth.name_header)} | {formatHeaderContractValue(settings.auth.email_header)}</span>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Global Role Mapping</span>
                        <span className="setting-desc">Map Entra groups or app roles into APEX Load roles such as viewer, editor, project_admin, and system_admin.</span>
                      </div>
                      <span className="settings-value-display cell-mono">{formatHeaderContractValue(settings.auth.roles_header, 'No global role header')}</span>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Project Role Mapping</span>
                        <span className="setting-desc">Emit assignments in the form project-id=viewer|editor;other-project=project_admin.</span>
                      </div>
                      <span className="settings-value-display cell-mono">{formatHeaderContractValue(settings.auth.project_roles_header, 'No project role header')}</span>
                    </div>
                  </div>
                  <div className="settings-subsection">
                    <div className="settings-manager-summary">
                      <div>
                        <span className="setting-label">Current Session Access</span>
                        <span className="setting-desc">
                          {authStatus?.authenticated && authStatus.user
                            ? `Signed in as ${authStatus.user.subject}. Inspect full identity, roles, and effective grants in Roles & access matrix.`
                            : 'Open the dashboard through the authenticating proxy so APEX Load receives identity and role headers.'}
                        </span>
                      </div>
                      <strong>{formatAuthStatusSummary(authStatus)}</strong>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Session role summary</span>
                        <span className="setting-desc">
                          {authStatus?.authenticated && authStatus.user
                            ? `${authStatus.user.display_name || authStatus.user.subject} — review roles, project assignments, and route grants.`
                            : 'No authenticated user detected on this request.'}
                        </span>
                      </div>
                      <button
                        className="btn btn-secondary btn-sm"
                        type="button"
                        onClick={() => selectDestination('roles', { preserveDraft: true })}
                      >
                        View session roles &amp; effective access
                      </button>
                    </div>
                  </div>
                  <div className="settings-subsection">
                    <div className="settings-manager-summary">
                      <div>
                        <span className="setting-label">Microsoft Entra ID Troubleshooting</span>
                        <span className="setting-desc">Use this checklist when APEX Load is configured for trusted headers but the current request is missing an authenticated identity.</span>
                      </div>
                      <strong>{authStatus?.authenticated ? 'Headers detected' : 'Check gateway mapping'}</strong>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Open Through Entra Gateway</span>
                        <span className="setting-desc">Reach the dashboard through the Entra-protected ingress or reverse proxy instead of calling the controller origin directly.</span>
                      </div>
                      <span className="settings-value-display">{authStatus?.authenticated ? 'Current request is authenticated' : 'Required for sign-in'}</span>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Subject Header Check</span>
                        <span className="setting-desc">Verify the gateway forwards the configured subject header on every authenticated request.</span>
                      </div>
                      <span className="settings-value-display cell-mono">{formatHeaderContractValue(settings.auth.user_header)}</span>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Role Header Check</span>
                        <span className="setting-desc">Forward either the global roles header or the project roles header so APEX Load can evaluate RBAC.</span>
                      </div>
                      <span className="settings-value-display cell-mono">{formatHeaderContractValue(settings.auth.roles_header, 'No global role header')} | {formatHeaderContractValue(settings.auth.project_roles_header, 'No project role header')}</span>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Gateway UX</span>
                        <span className="setting-desc">Provider label and login URL should point operators back to the correct Microsoft Entra ID entry point when APEX Load blocks unauthenticated access.</span>
                      </div>
                      <span className="settings-value-display">{settings.auth.provider_name?.trim() || 'Microsoft Entra ID'}{settings.auth.login_url?.trim() ? ` | ${settings.auth.login_url.trim()}` : ''}</span>
                    </div>
                  </div>
                </>
              )}
              {settings.auth.mode === 'oidc' && (
                <>
                  <div className="settings-subsection">
                    <div>
                      <span className="setting-label">OIDC Provider Presets</span>
                      <span className="setting-desc">Apply provider defaults for scopes, claims, and secret environment variables. Enter the client ID and confirm the registered redirect URL. Microsoft Entra derives the issuer from the tenant ID and cloud.</span>
                    </div>
                    <div className="settings-preset-row">
                      {OIDC_PROVIDER_PRESETS.map(preset => (
                        <button key={preset.id} type="button" className="btn btn-secondary" onClick={() => applyOIDCProviderPreset(preset)}>
                          {preset.label}
                        </button>
                      ))}
                    </div>
                    <p className="setting-desc">{OIDC_PROVIDER_PRESETS.find(preset => preset.provider_name === settings.auth.provider_name)?.description || 'Choose a preset, then fill the issuer, client, and callback values registered with your identity provider.'}</p>
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.oidc.provider_name')}>Provider Label</label>
                      <span id={fieldDescId('auth.oidc.provider_name')} className="setting-desc">Friendly identity provider name shown in the dashboard sign-in experience.</span>
                    </div>
                    <input id={fieldDomId('auth.oidc.provider_name')} aria-describedby={fieldDescId('auth.oidc.provider_name')} aria-label="Provider Label"
                      className="settings-input"
                      value={settings.auth.provider_name || ''}
                      readOnly={settings.auth.provider === 'entra'}
                      onChange={(e) => updateAuth('provider_name', e.target.value)}
                      placeholder="Microsoft Entra ID"
                    />
                  </div>
                  {settings.auth.provider === 'entra' ? (
                    <div className="settings-subsection">
                      <label className="setting-label">Tenant ID
                        <input
                          className="settings-input"
                          aria-label="Tenant ID"
                          {...fieldAccessibility('auth.entra_tenant_id')}
                          value={settings.auth.entra_tenant_id || ''}
                          onChange={e => updateAuth('entra_tenant_id', e.target.value)}
                        />
                      </label>
                      {renderFieldIssues('auth.entra_tenant_id')}
                      <label className="setting-label">Microsoft cloud
                        <select className="settings-select" aria-label="Microsoft cloud" value={settings.auth.entra_cloud || 'public'} onChange={e => updateAuth('entra_cloud', e.target.value as 'public' | 'usgov' | 'china')}>
                          <option value="public">Public</option><option value="usgov">US Government GCC High</option><option value="china">China</option>
                        </select>
                      </label>
                      <div>
                        <span className="setting-label">Derived issuer</span>
                        <output className="setting-desc cell-mono" aria-label="Derived issuer">{deriveEntraIssuer(settings.auth.entra_tenant_id, settings.auth.entra_cloud) || 'Enter a valid tenant ID to see the issuer URL.'}</output>
                      </div>
                      <label className="setting-label">Session lifetime (seconds)
                        <input
                          className="settings-input"
                          type="number"
                          min={1}
                          max={43200}
                          {...fieldAccessibility('auth.session_max_age_seconds')}
                          value={capacityFieldDrafts['auth.session_max_age_seconds'] ?? String(settings.auth.session_max_age_seconds ?? 28800)}
                          onChange={e => updateCapacityDraftNumber('auth.session_max_age_seconds', e.target.value, parsed => updateAuth('session_max_age_seconds', parsed))}
                        />
                      </label>
                      {renderFieldIssues('auth.session_max_age_seconds')}
                      <label className="settings-checkbox-label"><input type="checkbox" checked={settings.auth.auto_redirect ?? false} onChange={e => updateAuth('auto_redirect', e.target.checked)} /><span>Automatically open Microsoft sign-in</span></label>
                      <label className="settings-checkbox-label"><input type="checkbox" checked={settings.auth.jit_provisioning ?? true} onChange={e => updateAuth('jit_provisioning', e.target.checked)} /><span>Provision mapped users at sign-in</span></label>
                      <label className="settings-checkbox-label"><input type="checkbox" checked={settings.auth.single_sign_out ?? true} onChange={e => updateAuth('single_sign_out', e.target.checked)} /><span>Sign out of Microsoft</span></label>
                      <label className="settings-checkbox-label"><input type="checkbox" checked={settings.auth.graph_enabled ?? false} onChange={e => {
                        const enabled = e.target.checked
                        if (!enabled) {
                          clearCapacityDraftPrefix('auth.graph_sync_interval_seconds')
                          const savedInterval = savedSettings.auth.graph_sync_interval_seconds
                          const fallbackInterval = savedInterval !== undefined
                            && Number.isInteger(savedInterval)
                            && (savedInterval === 0 || (savedInterval >= 300 && savedInterval <= 7200))
                            ? savedInterval
                            : undefined
                          setSettings(prev => ({
                            ...prev,
                            auth: {
                              ...prev.auth,
                              graph_enabled: false,
                              graph_sync_interval_seconds: fallbackInterval,
                            },
                          }))
                          setSaveMessage('')
                          setRequestError('')
                          return
                        }
                        updateAuth('graph_enabled', true)
                      }} /><span>Enable Microsoft Graph</span></label>
                      {settings.auth.graph_enabled && <>
                        <label className="setting-label">Graph application client ID
                          <input
                            className="settings-input"
                            {...fieldAccessibility('auth.graph_client_id')}
                            value={settings.auth.graph_client_id || ''}
                            onChange={e => updateAuth('graph_client_id', e.target.value)}
                          />
                        </label>
                        {renderFieldIssues('auth.graph_client_id')}
                        <label className="setting-label">Graph credential
                          <select className="settings-select" value={settings.auth.graph_credential_type || 'client_secret'} onChange={e => updateAuth('graph_credential_type', e.target.value as 'client_secret' | 'workload_identity')}>
                            <option value="client_secret">Application secret</option><option value="workload_identity">AKS Workload Identity</option>
                          </select>
                        </label>
                        {settings.auth.graph_credential_type !== 'workload_identity' && <label className="setting-label">Graph client secret environment variable
                          <input className="settings-input" value={settings.auth.graph_client_secret_env_var ?? 'APEXLOAD_ENTRA_GRAPH_CLIENT_SECRET'} onChange={e => updateAuth('graph_client_secret_env_var', e.target.value)} />
                        </label>}
                        <label className="setting-label">Graph refresh interval (seconds)
                          <input
                            className="settings-input"
                            type="number"
                            min={0}
                            max={7200}
                            {...fieldAccessibility('auth.graph_sync_interval_seconds')}
                            value={capacityFieldDrafts['auth.graph_sync_interval_seconds'] ?? String(settings.auth.graph_sync_interval_seconds ?? 1800)}
                            onChange={e => updateCapacityDraftNumber('auth.graph_sync_interval_seconds', e.target.value, parsed => updateAuth('graph_sync_interval_seconds', parsed))}
                          />
                        </label>
                        {renderFieldIssues('auth.graph_sync_interval_seconds')}
                      </>}
                      <p className="setting-desc">Register a single-tenant web application. Add the HTTPS callback and sign-out return URLs and emit security group object IDs in the ID token.</p>
                    </div>
                  ) : (
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.issuer_url')}>Issuer URL</label>
                      <span id={fieldDescId('auth.issuer_url')} className="setting-desc">Absolute OIDC issuer URL used for discovery and ID-token verification.</span>
                    </div>
                    <input id={fieldDomId('auth.issuer_url')} {...fieldAccessibility('auth.issuer_url', fieldDescId('auth.issuer_url'))} aria-label="Issuer URL"
                      className="settings-input cell-mono"
                      value={settings.auth.issuer_url || ''}
                      onChange={(e) => updateAuth('issuer_url', e.target.value)}
                      placeholder="https://login.example.com/tenant/v2.0"
                    />
                    {renderFieldIssues('auth.issuer_url')}
                  </div>
                  )}
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.client_id')}>Client ID</label>
                      <span id={fieldDescId('auth.client_id')} className="setting-desc">OIDC client/application identifier registered for the dashboard.</span>
                    </div>
                    <input id={fieldDomId('auth.client_id')} {...fieldAccessibility('auth.client_id', fieldDescId('auth.client_id'))} aria-label="Client ID"
                      className="settings-input cell-mono"
                      value={settings.auth.client_id || ''}
                      onChange={(e) => updateAuth('client_id', e.target.value)}
                      placeholder="apexload-dashboard"
                    />
                    {renderFieldIssues('auth.client_id')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.client_secret_env_var')}>Client Secret Env Var</label>
                      <span id={fieldDescId('auth.client_secret_env_var')} className="setting-desc">Environment variable name read by the controller at runtime for the OIDC client secret.</span>
                    </div>
                    <input id={fieldDomId('auth.client_secret_env_var')} {...fieldAccessibility('auth.client_secret_env_var', fieldDescId('auth.client_secret_env_var'))} aria-label="Client Secret Env Var"
                      className="settings-input cell-mono"
                      value={settings.auth.client_secret_env_var || ''}
                      onChange={(e) => updateAuth('client_secret_env_var', e.target.value)}
                      placeholder="APEXLOAD_OIDC_CLIENT_SECRET"
                    />
                    {renderFieldIssues('auth.client_secret_env_var')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.redirect_url')}>Redirect URL</label>
                      <span id={fieldDescId('auth.redirect_url')} className="setting-desc">Absolute callback URL registered with the identity provider and served by the controller.</span>
                    </div>
                    <input id={fieldDomId('auth.redirect_url')} {...fieldAccessibility('auth.redirect_url', fieldDescId('auth.redirect_url'))} aria-label="Redirect URL"
                      className="settings-input cell-mono"
                      value={settings.auth.redirect_url || ''}
                      onChange={(e) => updateAuth('redirect_url', e.target.value)}
                      placeholder="https://apexload.example.com/api/v1/auth/callback"
                    />
                    {renderFieldIssues('auth.redirect_url')}
                  </div>
                  {settings.auth.provider !== 'entra' && <>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.scopes')}>Scopes</label>
                      <span id={fieldDescId('auth.scopes')} className="setting-desc">Comma or space-delimited OIDC scopes requested during sign-in.</span>
                    </div>
                    <input id={fieldDomId('auth.scopes')} {...fieldAccessibility('auth.scopes', fieldDescId('auth.scopes'))} aria-label="Scopes"
                      className="settings-input cell-mono"
                      value={formatAuthScopes(settings.auth.scopes)}
                      onChange={(e) => updateAuth('scopes', parseAuthScopes(e.target.value))}
                      placeholder="openid, profile, email"
                    />
                    {renderFieldIssues('auth.scopes')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.roles_claim')}>Roles Claim</label>
                      <span id={fieldDescId('auth.roles_claim')} className="setting-desc">Token claim used to map global RBAC roles such as viewer, editor, project_admin, or system_admin.</span>
                    </div>
                    <input id={fieldDomId('auth.roles_claim')} aria-describedby={fieldDescId('auth.roles_claim')} aria-label="Roles Claim"
                      className="settings-input cell-mono"
                      value={settings.auth.roles_claim || ''}
                      onChange={(e) => updateAuth('roles_claim', e.target.value)}
                      placeholder="roles"
                    />
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.project_roles_claim')}>Project Roles Claim</label>
                      <span id={fieldDescId('auth.project_roles_claim')} className="setting-desc">Token claim that carries project-scoped role assignments.</span>
                    </div>
                    <input id={fieldDomId('auth.project_roles_claim')} aria-describedby={fieldDescId('auth.project_roles_claim')} aria-label="Project Roles Claim"
                      className="settings-input cell-mono"
                      value={settings.auth.project_roles_claim || ''}
                      onChange={(e) => updateAuth('project_roles_claim', e.target.value)}
                      placeholder="project_roles"
                    />
                  </div>
                  </>}
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.session_secret_env_var')}>Session Secret Env Var</label>
                      <span id={fieldDescId('auth.session_secret_env_var')} className="setting-desc">Environment variable name read by the controller to sign the APEX Load auth session cookie.</span>
                    </div>
                    <input id={fieldDomId('auth.session_secret_env_var')} {...fieldAccessibility('auth.session_secret_env_var', fieldDescId('auth.session_secret_env_var'))} aria-label="Session Secret Env Var"
                      className="settings-input cell-mono"
                      value={settings.auth.session_secret_env_var || ''}
                      onChange={(e) => updateAuth('session_secret_env_var', e.target.value)}
                      placeholder="APEXLOAD_AUTH_SESSION_SECRET"
                    />
                    {renderFieldIssues('auth.session_secret_env_var')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('auth.logout_url')}>Post-Logout Redirect URL</label>
                      <span id={fieldDescId('auth.logout_url')} className="setting-desc">Optional absolute URL or absolute path used after APEX Load clears its local OIDC session.</span>
                    </div>
                    <input id={fieldDomId('auth.logout_url')} {...fieldAccessibility('auth.logout_url', fieldDescId('auth.logout_url'))} aria-label="Post-Logout Redirect URL"
                      className="settings-input cell-mono"
                      value={settings.auth.logout_url || ''}
                      onChange={(e) => updateAuth('logout_url', e.target.value)}
                      placeholder="/"
                    />
                    {renderFieldIssues('auth.logout_url')}
                  </div>
                  <div className="settings-subsection">
                    <div className="settings-manager-summary">
                      <div>
                        <span className="setting-label">Native OIDC Session Flow</span>
                        <span className="setting-desc">APEX Load redirects the dashboard through the identity provider, exchanges the authorization code, and then serves its own signed session cookie for API access.</span>
                      </div>
                      <strong>{settings.auth.provider_name?.trim() || 'OIDC Provider'}</strong>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Sign-In Route</span>
                        <span className="setting-desc">Dashboard entry point exposed by the controller when native OIDC mode is enabled.</span>
                      </div>
                      <span className="settings-value-display cell-mono">/api/v1/auth/login</span>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Callback Route</span>
                        <span className="setting-desc">Must match the registered redirect URI at the identity provider.</span>
                      </div>
                      <span className="settings-value-display cell-mono">{settings.auth.redirect_url?.trim() || 'Not configured'}</span>
                    </div>
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Claim Mapping</span>
                        <span className="setting-desc">APEX Load maps token claims back onto the same RBAC role catalog used by service accounts and project governance.</span>
                      </div>
                      <span className="settings-value-display cell-mono">{settings.auth.roles_claim?.trim() || 'roles'} | {settings.auth.project_roles_claim?.trim() || 'project_roles'}</span>
                    </div>
                  </div>
                </>
              )}
              {(settings.auth.mode === 'local' || settings.auth.mode === 'trusted_headers' || settings.auth.mode === 'oidc') && (
                <div className="settings-subsection">
                  <div className="settings-manager-summary">
                    <div>
                      <span className="setting-label">Auth Diagnostics</span>
                      <span className="setting-desc">Backend-owned readiness checks for the active auth mode. These checks surface missing env vars, invalid URLs, discovery failures, and missing gateway guidance before sign-in failures turn into guesswork.</span>
                    </div>
                    <strong>{formatAuthDiagnosticsHeadline(authDiagnostics)}</strong>
                  </div>
                  {authDiagnostics ? (
                    <>
                      <div className="setting-row">
                        <div className="setting-info">
                          <span className="setting-label">Readiness Summary</span>
                          <span className="setting-desc">Overall backend assessment for the current saved auth mode.</span>
                        </div>
                        <span className="settings-value-display">{authDiagnostics.summary}</span>
                      </div>
                      {authDiagnosticsStale && (
                        <div className="setting-row">
                          <div className="setting-info">
                            <span className="setting-label">Draft Changes Pending</span>
                            <span className="setting-desc">These diagnostics still reflect the last saved auth configuration.</span>
                          </div>
                          <span className="settings-value-display">Save changes to refresh diagnostics</span>
                        </div>
                      )}
                      {authDiagnostics.checks.map((check: DashboardAuthDiagnosticsCheck) => (
                        <div className="setting-row" key={check.id}>
                          <div className="setting-info">
                            <span className="setting-label">{check.label}</span>
                            <span className="setting-desc">{check.summary}</span>
                          </div>
                          <span className="settings-value-display">
                            {formatAuthDiagnosticStatus(check.status)}
                            {check.detail ? ` | ${check.detail}` : ''}
                          </span>
                        </div>
                      ))}
                    </>
                  ) : (
                    <div className="setting-row">
                      <div className="setting-info">
                        <span className="setting-label">Diagnostics Status</span>
                        <span className="setting-desc">APEX Load could not load the auth diagnostics payload for this session.</span>
                      </div>
                      <span className="settings-value-display">Unavailable</span>
                    </div>
                  )}
                </div>
              )}
                </>
              )}
            </div>
              </div>
              </fieldset>
            </section>

            <section
              id="settings-general-panel-governance"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-general-tab-governance"
              hidden={activeGeneralSubsection !== 'governance'}
            >
              <div className="settings-subsection-layout">
                {renderSettingsSubnav(
                  'Governance settings categories',
                  'settings-governance',
                  GOVERNANCE_SETTINGS_SUBSECTIONS,
                  activeGovernanceSubsection,
                  setActiveGovernanceSubsection,
                  governanceSubsectionSummaries,
                  undefined,
                  'governance',
                )}
                <section
                  id="settings-governance-panel-schedule-defaults"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-governance-tab-schedule-defaults"
                  hidden={activeGovernanceSubsection !== 'schedule-defaults'}
                >
                  <div className="settings-group">
                    {canManageSystem ? (
                      <div className="settings-subsection">
                        <div className="settings-manager-summary">
                          <div className="setting-info">
                            <span className="setting-label">{destinationTitle('scheduling')}</span>
                            <span className="setting-desc">Administrator-owned governance and calendar-window defaults applied when new recurring schedules are created.</span>
                          </div>
                          <strong>{formatSchedulePolicyLabel(settings.schedule_defaults.approval_policy || 'auto')}</strong>
                        </div>
                        <div className="setting-row">
                          <div className="setting-info">
                            <label className="setting-label" htmlFor={fieldDomId('schedule_defaults.approval_policy')}>Approval Policy</label>
                            <span id={fieldDescId('schedule_defaults.approval_policy')} className="setting-desc">Default review policy used by New run schedules before each recurring run materializes.</span>
                          </div>
                          <select id={fieldDomId('schedule_defaults.approval_policy')} aria-describedby={fieldDescId('schedule_defaults.approval_policy')} aria-label="Approval Policy"
                            className="settings-input"
                            value={settings.schedule_defaults.approval_policy || 'auto'}
                            disabled={formDisabled}
                            onChange={(e) => updateScheduleDefaults('approval_policy', e.target.value)}
                          >
                            <option value="auto">Auto approve</option>
                            <option value="manual_review">Manual review</option>
                            <option value="high_cost">High cost</option>
                            <option value="off_hours">Off hours</option>
                            <option value="production">Production</option>
                            <option value="quota_burst">Quota burst</option>
                          </select>
                        </div>
                        <div className="setting-row">
                          <div className="setting-info">
                            <label className="setting-label" htmlFor={fieldDomId('schedule_defaults.missed_run_policy')}>Missed Run Policy</label>
                            <span id={fieldDescId('schedule_defaults.missed_run_policy')} className="setting-desc">Default reconciliation behavior when the scheduler starts after one or more cron windows were missed.</span>
                          </div>
                          <select id={fieldDomId('schedule_defaults.missed_run_policy')} aria-describedby={fieldDescId('schedule_defaults.missed_run_policy')} aria-label="Missed Run Policy"
                            className="settings-input"
                            value={settings.schedule_defaults.missed_run_policy || 'skip'}
                            disabled={formDisabled}
                            onChange={(e) => updateScheduleDefaults('missed_run_policy', e.target.value)}
                          >
                            <option value="skip">Skip missed runs</option>
                            <option value="catch_up_once">Catch up once</option>
                            <option value="catch_up_all">Catch up all</option>
                            <option value="require_operator_decision">Require operator decision</option>
                          </select>
                        </div>
                        <div className="setting-row" data-setting-field="schedule_defaults.blackout_window">
                          <div className="setting-info">
                            <span id={fieldDomId('schedule_defaults.blackout_window')} className="setting-label">Blackout Window</span>
                            <span id={fieldDescId('schedule_defaults.blackout_window')} className="setting-desc">Optional default daily no-run range. Schedules apply it in their selected timezone.</span>
                          </div>
                          <div className="inline-create-row" role="group" aria-labelledby={fieldDomId('schedule_defaults.blackout_window')}>
                            <input {...fieldAccessibility('schedule_defaults.blackout', fieldDescId('schedule_defaults.blackout_window'))} aria-label="Blackout window start time"
                              className="settings-input"
                              value={settings.schedule_defaults.blackout_start_time || ''}
                              disabled={formDisabled}
                              onChange={(e) => updateScheduleDefaults('blackout_start_time', e.target.value)}
                              placeholder="00:00"
                            />
                            <input {...fieldAccessibility('schedule_defaults.blackout', fieldDescId('schedule_defaults.blackout_window'))} aria-label="Blackout window end time"
                              className="settings-input"
                              value={settings.schedule_defaults.blackout_end_time || ''}
                              disabled={formDisabled}
                              onChange={(e) => updateScheduleDefaults('blackout_end_time', e.target.value)}
                              placeholder="06:00"
                            />
                          </div>
                          {renderFieldIssues('schedule_defaults.blackout')}
                        </div>
                        <div className="setting-row" data-setting-field="schedule_defaults.availability_window">
                          <div className="setting-info">
                            <span id={fieldDomId('schedule_defaults.availability_window')} className="setting-label">Availability Window</span>
                            <span id={fieldDescId('schedule_defaults.availability_window')} className="setting-desc">Optional default weekday allowed-run range. Leave blank to allow all weekdays.</span>
                          </div>
                          <div className="inline-create-row" role="group" aria-labelledby={fieldDomId('schedule_defaults.availability_window')}>
                            <input {...fieldAccessibility('schedule_defaults.availability', fieldDescId('schedule_defaults.availability_window'))} aria-label="Availability window start time"
                              className="settings-input"
                              value={settings.schedule_defaults.availability_start_time || ''}
                              disabled={formDisabled}
                              onChange={(e) => updateScheduleDefaults('availability_start_time', e.target.value)}
                              placeholder="09:00"
                            />
                            <input {...fieldAccessibility('schedule_defaults.availability', fieldDescId('schedule_defaults.availability_window'))} aria-label="Availability window end time"
                              className="settings-input"
                              value={settings.schedule_defaults.availability_end_time || ''}
                              disabled={formDisabled}
                              onChange={(e) => updateScheduleDefaults('availability_end_time', e.target.value)}
                              placeholder="17:00"
                            />
                          </div>
                          {renderFieldIssues('schedule_defaults.availability')}
                        </div>
                      </div>
                    ) : (
                      <div className="settings-subsection">
                        <div className="settings-manager-summary">
                          <div className="setting-info">
                            <span className="setting-label">{destinationTitle('scheduling')}</span>
                            <span className="setting-desc">Administrator-owned governance and calendar-window defaults applied when new recurring schedules are created.</span>
                          </div>
                          <strong>View only</strong>
                        </div>
                        <div className="setting-row">
                          <div className="setting-info">
                            <span className="setting-label">Global Settings Permission Required</span>
                            <span className="setting-desc">Current session can view settings but cannot save schedule governance defaults.</span>
                          </div>
                        </div>
                      </div>
                    )}
                  </div>
                </section>

                <section
                  id="settings-governance-panel-script-imports"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-governance-tab-script-imports"
                  hidden={activeGovernanceSubsection !== 'script-imports'}
                >
                  <div className="settings-group">
                    {(!effectiveAuthAccessLoading && !canReadSystemSettings) ? (
                      <div className="settings-subsection" data-setting-field="script_imports.allow_source_secret_migration">
                        <div className="settings-manager-summary">
                          <div className="setting-info">
                            <span className="setting-label">{destinationTitle('imports')}</span>
                            <span className="setting-desc">
                              Controls whether project and system administrators may opt in to copying recoverable credential values from a protected import session into the project secret provider.
                            </span>
                          </div>
                          <strong>Restricted</strong>
                        </div>
                        <div className="setting-row">
                          <div className="setting-info">
                            <span className="setting-label">Global Settings Permission Required</span>
                            <span className="setting-desc">Global settings read access is required to inspect saved script import credential policy.</span>
                          </div>
                        </div>
                      </div>
                    ) : (
                      <div className="settings-subsection">
                        <div className="settings-manager-summary">
                          <div className="setting-info">
                            <span className="setting-label">{destinationTitle('imports')}</span>
                            <span className="setting-desc">
                              Controls whether project and system administrators may opt in to copying recoverable credential values from a protected import session into the project secret provider.
                            </span>
                          </div>
                          <span className={`script-health-token ${settings.script_imports.allow_source_secret_migration ? 'warning' : ''}`}>
                            {settings.script_imports.allow_source_secret_migration ? 'relaxed' : 'default'}
                          </span>
                        </div>
                        <div className="setting-row">
                          <div className="setting-info">
                            <label className="setting-label" htmlFor={fieldDomId('script_imports.allow_source_secret_migration')}>Allow source secret migration</label>
                            <span id={fieldDescId('script_imports.allow_source_secret_migration')} className="setting-desc">
                              Default off. Enabling exposes an unchecked import option to administrators only. Imports remain create-only and never overwrite an existing project secret.
                            </span>
                          </div>
                          <label className="settings-checkbox-label">
                            <input id={fieldDomId('script_imports.allow_source_secret_migration')} aria-describedby={fieldDescId('script_imports.allow_source_secret_migration')} aria-label="Allow source secret migration"
                              type="checkbox"
                              checked={settings.script_imports.allow_source_secret_migration}
                              disabled={formDisabled}
                              onChange={event => updateScriptImports({ allow_source_secret_migration: event.target.checked })}
                            />
                            <span>Allowed</span>
                          </label>
                        </div>
                        {!canManageSystem && (
                          <p className="settings-notice">Only a system administrator can change script import policy.</p>
                        )}
                      </div>
                    )}
                  </div>
                </section>

                <section
                  id="settings-governance-panel-service-account-apis"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-governance-tab-service-account-apis"
                  hidden={activeGovernanceSubsection !== 'service-account-apis'}
                >
                  <div className="settings-group" data-setting-field="access.governance.roles">
                    <RolesAndPermissionsPanel
                      authMode={!effectiveAuthAccessLoading && canReadSystemSettings && !loadFailed ? settings.auth.mode : authStatus?.mode}
                      authStatus={authStatus}
                      authRoles={authRoles}
                      authAccessResources={authAccessResources}
                      policyLoading={authPolicyLoading}
                      policyError={authPolicyError}
                      onRetryPolicy={() => void loadAuthPolicy()}
                      effectiveAuthAccessResources={effectiveAuthAccessResources}
                      projects={installationProjects}
                      domains={domains}
                      applicationRepository={applicationRepository}
                      activeDomain={activeDomain}
                      activeProject={selectedAccessProject || activeProject}
                      canSimulatePrincipals={canManageUserLifecycle}
                      canManageServiceAccounts={canManageServiceAccounts}
                      serviceAccounts={serviceAccountsLoaded ? serviceAccounts : undefined}
                      currentHash={currentHash}
                      active={
                        !hasDestinationNavigation
                          ? (activeSection === 'general' && activeGeneralSubsection === 'governance' && activeGovernanceSubsection === 'service-account-apis')
                          : currentDestination.id === 'roles'
                      }
                      onOpenServiceAccounts={onOpenAccessView || onOpenServiceAccounts || onNavigate ? () => {
                        if (onOpenAccessView) onOpenAccessView('accounts')
                        else if (onOpenServiceAccounts) onOpenServiceAccounts()
                        else onNavigate?.('access')
                      } : undefined}
                    />
                  </div>
                </section>

                <section
                  id="settings-governance-panel-recent-audit-events"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-governance-tab-recent-audit-events"
                  hidden={activeGovernanceSubsection !== 'recent-audit-events'}
                >
                  <div className="settings-group">
                    <div className="settings-subsection" data-setting-field="access.governance.audit">
                      <div className="settings-manager-summary">
                        <div className="setting-info">
                          <span className="setting-label">{destinationTitle('audit')}</span>
                          <span className="setting-desc">Backend-recorded governance history for settings changes, project administration, service-account provisioning, and core test control actions.</span>
                        </div>
                        <strong>{formatAuditSummary()}</strong>
                      </div>
                      <AuditTrailWorkspace
                        mode="audit-events"
                        canQuery={auditQueryEnabled}
                        permissionsLoading={effectiveAuthAccessLoading}
                        canExportAll={false}
                        projects={installationProjects}
                        domains={domains}
                        activeDomain={activeDomain}
                        activeProject={selectedAccessProject || activeProject}
                        seedWorkspaceScope={false}
                        autoSelectFirst={accessSettings}
                        selectedEventId={selectedAuditEvent?.id}
                        highlightSelection={accessSettings && !activeRightRailCollapsed}
                        onSelectEvent={accessSettings ? (event, options) => {
                          setSelectedAuditEvent(event)
                          if (options?.userInitiated && event) {
                            setAccessRightRailCollapsed(false)
                            writeStoredString(ACCESS_RIGHT_RAIL_COLLAPSED_KEY, 'false')
                            setAuditDetailsFocusTrigger(value => value + 1)
                          }
                        } : undefined}
                        onStateChange={meta => {
                          setAuditEventCount(meta.count)
                          setAuditLoading(meta.loading)
                          setAuditLoadFailed(meta.loadFailed)
                          setAuditSettled(Boolean(meta.hasSettled))
                        }}
                        onFilterChange={setAuditFiltersForRail}
                        emptyMessage="No audit events yet"
                      />
                    </div>
                  </div>
                </section>
              </div>
            </section>
          </div>
          </div>
        </div>

        <div
          id="settings-section-thresholds"
          className={sectionClass}
          hidden={activeSection !== 'thresholds'}
          style={{ order: getSectionOrder('thresholds') }}
        >
          <div className="settings-group">
            <fieldset className="settings-fieldset" disabled={formDisabled}>
            <div className="settings-subgroup-header">
              <span className="settings-subgroup-title">{destinationTitle('thresholds')}</span>
              <span className="settings-subgroup-desc">Live alerts and automatic stops while a run is in progress. These never decide a run&apos;s pass or fail verdict. <button type="button" className="link-button" onClick={() => selectDestination('metric-slas', { preserveDraft: true })}>Set pass/fail limits in Metric SLAs</button></span>
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('thresholds.max_error_rate_pct')}>Max Error Rate (%)</label>
                <span id={fieldDescId('thresholds.max_error_rate_pct')} className="setting-desc">Optional: a breach auto-stops the run and raises a live alert plus configured notification webhooks</span>
              </div>
              <input id={fieldDomId('thresholds.max_error_rate_pct')} {...fieldAccessibility('thresholds.max_error_rate_pct', fieldDescId('thresholds.max_error_rate_pct'))} aria-label="Max Error Rate (%)"
                className="settings-input settings-input-number"
                type="number"
                min={0}
                max={100}
                step={0.1}
                value={settings.thresholds.max_error_rate_pct ?? ''}
                onChange={(e) => updateThreshold('max_error_rate_pct', e.target.value)}
                placeholder="Not configured"
              />
            </div>
            {renderFieldIssues('thresholds.max_error_rate_pct')}
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('thresholds.max_p99_latency_ms')}>Max Response Time (P99 ms)</label>
                <span id={fieldDescId('thresholds.max_p99_latency_ms')} className="setting-desc">Optional: a breach raises a live alert and notification webhooks. Alert-only unless a stop sample count is set below.</span>
              </div>
              <input id={fieldDomId('thresholds.max_p99_latency_ms')} {...fieldAccessibility('thresholds.max_p99_latency_ms', fieldDescId('thresholds.max_p99_latency_ms'), 'thresholds.p99_latency_stop_consecutive_samples')} aria-label="Max Response Time (P99 ms)"
                className="settings-input settings-input-number"
                type="number"
                min={1}
                step={1}
                value={settings.thresholds.max_p99_latency_ms ?? ''}
                onChange={(e) => updateThreshold('max_p99_latency_ms', e.target.value)}
                placeholder="Not configured"
              />
            </div>
            {renderFieldIssues('thresholds.max_p99_latency_ms')}
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('thresholds.p99_latency_stop_consecutive_samples')}>P99 Stop After Breached Samples</label>
                <span id={fieldDescId('thresholds.p99_latency_stop_consecutive_samples')} className="setting-desc">Optional: auto-stop the run after this many consecutive metrics samples above Max Response Time (P99). Samples arrive once per metrics interval on local runs and about once per second on distributed runs. Blank keeps P99 alert-only.</span>
              </div>
              <input id={fieldDomId('thresholds.p99_latency_stop_consecutive_samples')} {...fieldAccessibility('thresholds.p99_latency_stop_consecutive_samples', fieldDescId('thresholds.p99_latency_stop_consecutive_samples'))} aria-label="P99 Stop After Breached Samples"
                className="settings-input settings-input-number"
                type="number"
                min={0}
                step={1}
                value={settings.thresholds.p99_latency_stop_consecutive_samples ?? ''}
                onChange={(e) => updateThreshold('p99_latency_stop_consecutive_samples', e.target.value)}
                placeholder="Alert only"
              />
            </div>
            {renderFieldIssues('thresholds.p99_latency_stop_consecutive_samples')}
            <div data-setting-field="thresholds.phase_latency">
              <PhaseLatencyThresholdEditor
                rules={settings.thresholds.phase_latency}
                onChange={updatePhaseLatencyRules}
                onRemoveRule={removePhaseLatencyRule}
                onTouchFields={markFieldsTouched}
                fieldAccessibility={fieldAccessibility}
                renderFieldIssues={renderFieldIssues}
              />
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('thresholds.max_avg_server_processing_ms')}>Max Avg Server Processing (ms)</label>
                <span id={fieldDescId('thresholds.max_avg_server_processing_ms')} className="setting-desc">Optional: a breach raises a live alert for the worst transaction — it does not stop the run</span>
              </div>
              <input id={fieldDomId('thresholds.max_avg_server_processing_ms')} {...fieldAccessibility('thresholds.max_avg_server_processing_ms', fieldDescId('thresholds.max_avg_server_processing_ms'))} aria-label="Max Avg Server Processing (ms)"
                className="settings-input settings-input-number"
                type="number"
                min={1}
                step={1}
                value={settings.thresholds.max_avg_server_processing_ms ?? ''}
                onChange={(e) => updateThreshold('max_avg_server_processing_ms', e.target.value)}
                placeholder="Not configured"
              />
            </div>
            {renderFieldIssues('thresholds.max_avg_server_processing_ms')}
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('thresholds.max_avg_transfer_ms')}>Max Avg Transfer Time (ms)</label>
                <span id={fieldDescId('thresholds.max_avg_transfer_ms')} className="setting-desc">Optional: a breach raises a live alert for the worst transaction — it does not stop the run</span>
              </div>
              <input id={fieldDomId('thresholds.max_avg_transfer_ms')} {...fieldAccessibility('thresholds.max_avg_transfer_ms', fieldDescId('thresholds.max_avg_transfer_ms'))} aria-label="Max Avg Transfer Time (ms)"
                className="settings-input settings-input-number"
                type="number"
                min={1}
                step={1}
                value={settings.thresholds.max_avg_transfer_ms ?? ''}
                onChange={(e) => updateThreshold('max_avg_transfer_ms', e.target.value)}
                placeholder="Not configured"
              />
            </div>
            {renderFieldIssues('thresholds.max_avg_transfer_ms')}
            <div className="settings-subgroup-header">
              <span className="settings-subgroup-title">Fleet Alerts</span>
              <span className="settings-subgroup-desc">Free-slot floors for routed fleet alerts and their webhooks. The per-generator capacity badge stays a relative heuristic (20% of that generator's own capacity), so these floors change alerts only.</span>
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('thresholds.fleet_constrained_available_slots')}>Fleet Constrained Free Slots</label>
                <span id={fieldDescId('thresholds.fleet_constrained_available_slots')} className="setting-desc">Optional: warn when a generator has this many or fewer free VUser slots</span>
              </div>
              <input id={fieldDomId('thresholds.fleet_constrained_available_slots')} {...fieldAccessibility('thresholds.fleet_constrained_available_slots', fieldDescId('thresholds.fleet_constrained_available_slots'), 'thresholds.fleet_saturated_available_slots')} aria-label="Fleet Constrained Free Slots"
                className="settings-input settings-input-number"
                type="number"
                min={0}
                step={1}
                value={settings.thresholds.fleet_constrained_available_slots ?? ''}
                onChange={(e) => updateThreshold('fleet_constrained_available_slots', e.target.value)}
                placeholder="Inventory default"
              />
            </div>
            {renderFieldIssues('thresholds.fleet_constrained_available_slots')}
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('thresholds.fleet_saturated_available_slots')}>Fleet Saturated Free Slots</label>
                <span id={fieldDescId('thresholds.fleet_saturated_available_slots')} className="setting-desc">Optional: mark danger when a generator has this many or fewer free VUser slots. Must be less than the constrained threshold.</span>
              </div>
              <input id={fieldDomId('thresholds.fleet_saturated_available_slots')} {...fieldAccessibility('thresholds.fleet_saturated_available_slots', fieldDescId('thresholds.fleet_saturated_available_slots'))} aria-label="Fleet Saturated Free Slots"
                className="settings-input settings-input-number"
                type="number"
                min={0}
                step={1}
                value={settings.thresholds.fleet_saturated_available_slots ?? ''}
                onChange={(e) => updateThreshold('fleet_saturated_available_slots', e.target.value)}
                placeholder="0"
              />
            </div>
            {renderFieldIssues('thresholds.fleet_saturated_available_slots')}
            <div className="settings-subgroup-header">
              <span className="settings-subgroup-title">Telemetry Pipeline</span>
              <span className="settings-subgroup-desc">Time budgets for each stage of the live metrics pipeline. Sample age, generator capture, transport and controller fan-out breaches surface as telemetry diagnostics warnings; the browser render budget is advisory only.</span>
            </div>
            {TELEMETRY_BUDGET_ROWS.map(row => (
              <div key={row.key}>
                <div className="setting-row">
                  <div className="setting-info">
                    <label className="setting-label" htmlFor={fieldDomId(`thresholds.${row.key}`)}>{row.label}</label>
                    <span id={fieldDescId(`thresholds.${row.key}`)} className="setting-desc">{row.desc}</span>
                  </div>
                  <input
                    id={fieldDomId(`thresholds.${row.key}`)}
                    {...fieldAccessibility(`thresholds.${row.key}`, fieldDescId(`thresholds.${row.key}`))}
                    className="settings-input settings-input-number"
                    type="number"
                    min={0}
                    step={1}
                    value={settings.thresholds[row.key] ?? ''}
                    onChange={(e) => updateThreshold(row.key, e.target.value)}
                    placeholder={String(TELEMETRY_BUDGET_DEFAULTS[row.key])}
                  />
                  {settings.thresholds[row.key] !== TELEMETRY_BUDGET_DEFAULTS[row.key] && (
                    <button
                      className="btn btn-ghost btn-sm"
                      type="button"
                      onClick={() => updateThreshold(row.key, String(TELEMETRY_BUDGET_DEFAULTS[row.key]))}
                    >
                      Reset to default ({TELEMETRY_BUDGET_DEFAULTS[row.key]} ms)
                    </button>
                  )}
                </div>
                {renderFieldIssues(`thresholds.${row.key}`)}
              </div>
            ))}
            </fieldset>
          </div>
        </div>

        <div
          id="settings-section-metric-slas"
          className={sectionClass}
          hidden={activeSection !== 'metric-slas'}
          style={{ order: getSectionOrder('metric-slas') }}
        >
          <div className="settings-group">
            <fieldset className="settings-fieldset" disabled={formDisabled}>
              <div className="settings-subgroup-header">
                <span className="settings-subgroup-title">{destinationTitle('metric-slas')}</span>
                <span className="settings-subgroup-desc">Pass/fail limits judged when a run ends and shown in the run report. They never alert or stop a run. For live alerts and automatic stops, use <button type="button" className="link-button" onClick={() => selectDestination('thresholds', { preserveDraft: true })}>Alert &amp; stop policies</button>.</span>
              </div>
              <div data-setting-field="metric_slas.defaults">
                <MetricSlaDefaultsEditor
                  defaults={settings.metric_slas?.defaults ?? []}
                  onChange={updateMetricSlaDefaults}
                  onRemove={removeMetricSlaDefault}
                  catalog={metricSlaCatalog.data?.catalog}
                  catalogError={metricSlaCatalog.error}
                  onRetryCatalog={metricSlaCatalog.retry}
                  savedIds={savedMetricSlaIds}
                  fieldAccessibility={fieldAccessibility}
                  renderFieldIssues={renderFieldIssues}
                />
              </div>
            </fieldset>
          </div>
        </div>

        <div
          id="settings-section-capacity"
          className={sectionClass}
          hidden={activeSection !== 'capacity'}
          style={{ order: getSectionOrder('capacity') }}
        >
          <div className="settings-subsection-layout">
            {renderSettingsSubnav(
              'Capacity settings categories',
              'settings-capacity',
              CAPACITY_SETTINGS_SUBSECTIONS,
              activeCapacitySubsection,
              setActiveCapacitySubsection,
              capacitySubsectionSummaries,
              capacityIssueBadges,
              'capacity',
            )}
            <section
              id="settings-capacity-panel-availability"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-capacity-tab-availability"
              hidden={activeCapacitySubsection !== 'availability'}
            >
              <div className="settings-group">
            <div className="settings-status-block">
              <div className="settings-status-header">
                <span className="settings-status-title">Current Availability Snapshot</span>
                <span className={`settings-status-badge ${availabilitySnapshot ? 'ready' : 'unknown'}`}>
                  {availabilitySnapshot ? (availabilitySnapshot.source === 'configured' ? 'Configured inventory' : 'Capacity snapshot') : 'Unavailable'}
                </span>
              </div>
              <div className="settings-status-grid">
                <div className="settings-status-item">
                  <span className="settings-status-label">Source</span>
                  <strong>{availabilitySourceLabel}</strong>
                </div>
                <div className="settings-status-item">
                  <span className="settings-status-label">Effective Available</span>
                  <strong>{availabilitySnapshot?.effective_available_generators ?? settings.capacity_planning.availability.configured_available_generators}</strong>
                </div>
                <div className="settings-status-item">
                  <span className="settings-status-label">Configured ceiling</span>
                  <strong>{availabilitySnapshot?.configured_available_generators ?? settings.capacity_planning.availability.configured_available_generators}</strong>
                </div>
                <div className="settings-status-item">
                  <span className="settings-status-label">Live Snapshot</span>
                  <strong>{availabilitySnapshot?.live_available_generators ?? 'Not provided'}</strong>
                </div>
              </div>
              <p className="settings-status-copy">
                Advisory calculations and pre-start checks use this snapshot when availability source is set to configured plus live.
              </p>
              {availabilitySnapshot?.warnings && availabilitySnapshot.warnings.length > 0 && (
                <div className="settings-status-warnings" role="status">
                  {availabilitySnapshot.warnings.map((warning) => (
                    <p key={warning}>{warning}</p>
                  ))}
                </div>
              )}
            </div>
            <fieldset className="settings-fieldset" disabled={formDisabled}>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('capacity_planning.availability.source')}>Availability Source</label>
                <span id={fieldDescId('capacity_planning.availability.source')} className="setting-desc">Choose whether capacity advice should stop at configured inventory or also honor the latest live generator snapshot</span>
              </div>
              <select id={fieldDomId('capacity_planning.availability.source')} aria-describedby={fieldDescId('capacity_planning.availability.source')} aria-label="Availability Source"
                className="settings-input"
                value={settings.capacity_planning.availability.source}
                onChange={(e) => updateAvailability('source', e.target.value)}
              >
                <option value="configured">Configured generators only</option>
                <option value="configured_plus_live">Configured plus live availability</option>
              </select>
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('capacity_planning.availability.configured_available_generators')}>Configured Available Generators</label>
                <span id={fieldDescId('capacity_planning.availability.configured_available_generators')} className="setting-desc">Configured inventory ceiling. When live snapshots are enabled, the effective available count is the lower of this value and the latest runtime snapshot.</span>
              </div>
              <input id={fieldDomId('capacity_planning.availability.configured_available_generators')} {...fieldAccessibility('capacity_planning.availability.configured_available_generators', fieldDescId('capacity_planning.availability.configured_available_generators'))} aria-label="Configured Available Generators"
                className="settings-input settings-input-number"
                inputMode="numeric"
                value={capacityFieldDrafts['capacity_planning.availability.configured_available_generators'] ?? String(settings.capacity_planning.availability.configured_available_generators)}
                onChange={(e) => updateAvailability('configured_available_generators', e.target.value)}
              />
            </div>
            {renderFieldIssues('capacity_planning.availability.configured_available_generators')}
            </fieldset>
              </div>
            </section>

            <section
              id="settings-capacity-panel-generator"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-capacity-tab-generator"
              hidden={activeCapacitySubsection !== 'generator'}
            >
              <div className="settings-group">
            <fieldset className="settings-fieldset" disabled={formDisabled}>
            <div className="settings-subsection">
              <div>
                <span className="setting-label">Generator Presets</span>
                <span className="setting-desc">Apply common sizing defaults, then tune individual fields below.</span>
              </div>
              <div className="settings-preset-row">
                {GENERATOR_PRESETS.map(preset => (
                  <button key={preset.id} type="button" className="btn btn-secondary" onClick={() => applyGeneratorPreset(preset)}>
                    {preset.label}
                  </button>
                ))}
                <button type="button" className="btn btn-secondary" onClick={applyLiveGeneratorPreset}>
                  Live Pod Capacity
                </button>
              </div>
              <p className="setting-desc">Live Pod Capacity uses connected generators' reported pod CPU, pod memory, VUser capacity, and count from the controller inventory. Network remains manual for now.</p>
            </div>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('capacity_planning.headroom_pct')}>Headroom (%)</label>
                <span id={fieldDescId('capacity_planning.headroom_pct')} className="setting-desc">Reserve spare generator capacity when estimating pod requirements. 0 uses full generator capacity.</span>
              </div>
              <input id={fieldDomId('capacity_planning.headroom_pct')} {...fieldAccessibility('capacity_planning.headroom_pct', fieldDescId('capacity_planning.headroom_pct'))} aria-label="Headroom (%)"
                className="settings-input settings-input-number"
                inputMode="numeric"
                value={capacityFieldDrafts['capacity_planning.headroom_pct'] ?? String(settings.capacity_planning.headroom_pct)}
                onChange={(e) => updateCapacityPlanning('headroom_pct', e.target.value)}
              />
            </div>
            {renderFieldIssues('capacity_planning.headroom_pct')}
            <label className="setting-row" data-setting-field="capacity_planning.pod_reservations_enabled">
              <span className="setting-label">Enforce peak pod reservations</span>
              <input type="checkbox" checked={Boolean(settings.capacity_planning.pod_reservations_enabled)} onChange={event => setSettings(prev => ({ ...prev, capacity_planning: { ...prev.capacity_planning, pod_reservations_enabled: event.target.checked } }))} />
            </label>
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('capacity_planning.generator.cpu_cores')}>Generator CPU (cores)</label>
                <span id={fieldDescId('capacity_planning.generator.cpu_cores')} className="setting-desc">Baseline CPU available per load generator pod or machine</span>
              </div>
              <input id={fieldDomId('capacity_planning.generator.cpu_cores')} {...fieldAccessibility('capacity_planning.generator.cpu_cores', fieldDescId('capacity_planning.generator.cpu_cores'))} aria-label="Generator CPU (cores)"
                className="settings-input settings-input-number"
                inputMode="decimal"
                value={capacityFieldDrafts['capacity_planning.generator.cpu_cores'] ?? String(settings.capacity_planning.generator.cpu_cores)}
                onChange={(e) => updateGenerator('cpu_cores', e.target.value)}
              />
            </div>
            {renderFieldIssues('capacity_planning.generator.cpu_cores')}
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('capacity_planning.generator.memory_mb')}>Generator Memory (MB)</label>
                <span id={fieldDescId('capacity_planning.generator.memory_mb')} className="setting-desc">Baseline memory available per load generator pod or machine</span>
              </div>
              <input id={fieldDomId('capacity_planning.generator.memory_mb')} {...fieldAccessibility('capacity_planning.generator.memory_mb', fieldDescId('capacity_planning.generator.memory_mb'))} aria-label="Generator Memory (MB)"
                className="settings-input settings-input-number"
                inputMode="numeric"
                value={capacityFieldDrafts['capacity_planning.generator.memory_mb'] ?? String(settings.capacity_planning.generator.memory_mb)}
                onChange={(e) => updateGenerator('memory_mb', e.target.value)}
              />
            </div>
            {renderFieldIssues('capacity_planning.generator.memory_mb')}
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('capacity_planning.generator.network_mbps')}>Generator Network (Mbps)</label>
                <span id={fieldDescId('capacity_planning.generator.network_mbps')} className="setting-desc">Estimated network throughput budget per load generator</span>
              </div>
              <input id={fieldDomId('capacity_planning.generator.network_mbps')} {...fieldAccessibility('capacity_planning.generator.network_mbps', fieldDescId('capacity_planning.generator.network_mbps'))} aria-label="Generator Network (Mbps)"
                className="settings-input settings-input-number"
                inputMode="numeric"
                value={capacityFieldDrafts['capacity_planning.generator.network_mbps'] ?? String(settings.capacity_planning.generator.network_mbps)}
                onChange={(e) => updateGenerator('network_mbps', e.target.value)}
              />
            </div>
            {renderFieldIssues('capacity_planning.generator.network_mbps')}
            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor={fieldDomId('capacity_planning.generator.max_vusers')}>Generator Max VUsers</label>
                <span id={fieldDescId('capacity_planning.generator.max_vusers')} className="setting-desc">Planning ceiling for VUsers one generator should carry before headroom. Used for sizing and admission math; the hard runtime cap is each generator's own APEXLOAD_GENERATOR_MAX_VUSERS.</span>
              </div>
              <input id={fieldDomId('capacity_planning.generator.max_vusers')} {...fieldAccessibility('capacity_planning.generator.max_vusers', fieldDescId('capacity_planning.generator.max_vusers'))} aria-label="Generator Max VUsers"
                className="settings-input settings-input-number"
                inputMode="numeric"
                value={capacityFieldDrafts['capacity_planning.generator.max_vusers'] ?? String(settings.capacity_planning.generator.max_vusers)}
                onChange={(e) => updateGenerator('max_vusers', e.target.value)}
              />
            </div>
            {renderFieldIssues('capacity_planning.generator.max_vusers')}
            </fieldset>
              </div>
            </section>

            <section
              id="settings-capacity-panel-reservations"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-capacity-tab-reservations"
              hidden={activeCapacitySubsection !== 'reservations'}
            >
              <div className="settings-group">
            <fieldset className="settings-fieldset" disabled={formDisabled}>
            <div className="settings-subsection" data-testid="capacity-reservations">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">Standing allocations</span>
                  <span className="setting-desc">Reserve generators for a project so other tenants are bounded to the shared pool. Optionally limit the allocation to a time window; scheduled bookings are managed separately in Monitoring → Schedules; leave blank for an always-active reservation. Scope a reservation to a fleet pool to draw from that pool's envelope instead of the global inventory.</span>
                </div>
                <strong>{(settings.capacity_planning.reservations ?? []).length}{hasUnsavedChanges ? ' draft allocations' : ' saved allocations'}</strong>
              </div>
              <p className={`settings-status-copy ${reservationUsage.overbooked ? 'text-danger' : ''}`} data-testid="reservation-usage-summary">
                {reservationUsage.reserved} of {reservationUsage.configured} generator{reservationUsage.configured === 1 ? '' : 's'} reserved by always-active global reservations — {reservationUsage.overbooked ? `over by ${reservationUsage.reserved - reservationUsage.configured}` : `${reservationUsage.free} free`}.
              </p>
              {(settings.capacity_planning.reservations ?? []).map((reservation, index) => (
                <div key={`reservation-${index}`}>
                  <div className="capacity-reservation-row setting-row">
                    <select data-setting-field="capacity_planning.reservations.project_id" data-setting-row-index={index} {...fieldAccessibility(`capacity_planning.reservations.${index}.project_id`)} className="settings-input" aria-label="Reservation project" value={reservation.project_id} onChange={event => updateReservation(index, { project_id: event.target.value })}>
                      <option value="">Select project</option>
                      {projects.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
                      {reservation.project_id && !projects.some(project => project.id === reservation.project_id) && <option value={reservation.project_id}>Unavailable project ({reservation.project_id})</option>}
                    </select>
                    <input
                      data-setting-field="capacity_planning.reservations.reserved_generators"
                      data-setting-row-index={index}
                      {...fieldAccessibility(`capacity_planning.reservations.${index}.reserved_generators`)}
                      className="settings-input"
                      inputMode="numeric"
                      placeholder="Generators"
                      aria-label="Reserved generators"
                      value={capacityFieldDrafts[`capacity_planning.reservations.${index}.reserved_generators`] ?? String(reservation.reserved_generators)}
                      onChange={event => updateCapacityDraftNumber(`capacity_planning.reservations.${index}.reserved_generators`, event.target.value, parsed => updateReservation(index, { reserved_generators: parsed }))}
                    />
                    <select
                      data-setting-field="capacity_planning.reservations.pool_id"
                      data-setting-row-index={index}
                      {...fieldAccessibility(`capacity_planning.reservations.${index}.pool_id`)}
                      className="settings-input"
                      aria-label="Reservation pool"
                      value={reservation.pool_id ?? ''}
                      onChange={event => updateReservation(index, { pool_id: event.target.value })}
                    >
                      <option value="">Global envelope</option>
                      {(fleetPools ?? []).map(pool => (
                        <option key={pool.id} value={pool.id}>{pool.name}</option>
                      ))}
                      {reservation.pool_id && !(fleetPools ?? []).some(pool => pool.id === reservation.pool_id) && (
                        <option value={reservation.pool_id}>
                          {fleetPools === null ? `${reservation.pool_id} (pool list unavailable)` : `${reservation.pool_id} (unknown pool)`}
                        </option>
                      )}
                    </select>
                    <input
                      data-setting-field="capacity_planning.reservations.window"
                      data-setting-row-index={index}
                      {...fieldAccessibility(`capacity_planning.reservations.${index}.window`)}
                      className="settings-input"
                      type="datetime-local"
                      aria-label="Reservation start"
                      value={toDatetimeLocal(reservation.starts_at)}
                      onChange={event => updateReservation(index, { starts_at: fromDatetimeLocal(event.target.value) })}
                    />
                    <input
                      data-setting-field="capacity_planning.reservations.window"
                      data-setting-row-index={index}
                      {...fieldAccessibility(`capacity_planning.reservations.${index}.window`)}
                      className="settings-input"
                      type="datetime-local"
                      aria-label="Reservation end"
                      value={toDatetimeLocal(reservation.ends_at)}
                      onChange={event => updateReservation(index, { ends_at: fromDatetimeLocal(event.target.value) })}
                    />
                    <button className="btn btn-ghost" type="button" onClick={() => removeReservation(index)}>Remove</button>
                  </div>
                  {renderFieldIssues(`capacity_planning.reservations.${index}.project_id`)}
                  {renderFieldIssues(`capacity_planning.reservations.${index}.reserved_generators`)}
                  {renderFieldIssues(`capacity_planning.reservations.${index}.pool_id`)}
                  {renderFieldIssues(`capacity_planning.reservations.${index}.window`)}
                </div>
              ))}
              {renderFieldIssues('capacity_planning.reservations')}
              <button className="btn btn-secondary" type="button" onClick={addReservation}>Add standing allocation</button>
            </div>
            </fieldset>
              </div>
            </section>

            <section
              id="settings-capacity-panel-retention"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-capacity-tab-retention"
              hidden={activeCapacitySubsection !== 'retention'}
            >
              <div className="settings-group">
            <fieldset className="settings-fieldset" disabled={formDisabled}>
            <div className="settings-subsection">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">{destinationTitle('retention')}</span>
                  <span className="setting-desc">Plan and apply audited archive pruning through the same retention executor used by the API.</span>
                </div>
                <strong>{archiveRetentionPlan ? archiveRetentionPlan.summary.candidate_count : '-'}</strong>
              </div>
              <div className="setting-row">
                <div className="setting-info">
                  <label className="setting-label" htmlFor={fieldDomId('archive_retention.enabled')}>Retention Enabled</label>
                  <span id={fieldDescId('archive_retention.enabled')} className="setting-desc">When enabled, dry-run and apply operations evaluate archived runs against the saved retention policy.</span>
                </div>
                <label className="settings-checkbox-label">
                  <input id={fieldDomId('archive_retention.enabled')} aria-describedby={fieldDescId('archive_retention.enabled')} aria-label="Retention Enabled"
                    type="checkbox"
                    checked={settings.archive_retention.enabled}
                    onChange={event => updateArchiveRetention('enabled', event.target.checked)}
                  />
                  <span>Enabled</span>
                </label>
              </div>
              <div className="setting-row">
                <div className="setting-info">
                  <label className="setting-label" htmlFor={fieldDomId('archive_retention.default_retention_days')}>Default Retention Days</label>
                  <span id={fieldDescId('archive_retention.default_retention_days')} className="setting-desc">Archives older than this policy window become prune candidates unless a scoped policy matches first.</span>
                </div>
                <input id={fieldDomId('archive_retention.default_retention_days')} {...fieldAccessibility('archive_retention.default_retention_days', fieldDescId('archive_retention.default_retention_days'))} aria-label="Default Retention Days"
                  className="settings-input settings-input-number"
                  inputMode="numeric"
                  value={capacityFieldDrafts['archive_retention.default_retention_days'] ?? String(settings.archive_retention.default_retention_days)}
                  onChange={event => updateArchiveRetention('default_retention_days', event.target.value)}
                />
              </div>
              {renderFieldIssues('archive_retention.default_retention_days')}
              <div className="setting-row">
                <div className="setting-info">
                  <label className="setting-label" htmlFor={fieldDomId('archive_retention.har_retention_days')}>HAR Retention Days</label>
                  <span id={fieldDescId('archive_retention.har_retention_days')} className="setting-desc">Browser HAR artifacts can contain request and response bodies, so they use this shorter retention window.</span>
                </div>
                <input id={fieldDomId('archive_retention.har_retention_days')} {...fieldAccessibility('archive_retention.har_retention_days', fieldDescId('archive_retention.har_retention_days'))} aria-label="HAR Retention Days"
                  className="settings-input settings-input-number"
                  inputMode="numeric"
                  value={capacityFieldDrafts['archive_retention.har_retention_days'] ?? String(settings.archive_retention.har_retention_days ?? 7)}
                  onChange={event => updateArchiveRetention('har_retention_days', event.target.value)}
                />
              </div>
              {renderFieldIssues('archive_retention.har_retention_days')}
              <div className="setting-row">
                <div className="setting-info">
                  <label className="setting-label" htmlFor={fieldDomId('archive_retention.device_evidence_retention_days')}>Device evidence retention days</label>
                  <span id={fieldDescId('archive_retention.device_evidence_retention_days')} className="setting-desc">Device screen recordings and screenshots can show personal data, so they are served for this many days after a run (7 by default).</span>
                </div>
                <input id={fieldDomId('archive_retention.device_evidence_retention_days')} {...fieldAccessibility('archive_retention.device_evidence_retention_days', fieldDescId('archive_retention.device_evidence_retention_days'))} aria-label="Device evidence retention days"
                  className="settings-input settings-input-number"
                  inputMode="numeric"
                  value={capacityFieldDrafts['archive_retention.device_evidence_retention_days'] ?? String(settings.archive_retention.device_evidence_retention_days ?? 7)}
                  onChange={event => updateArchiveRetention('device_evidence_retention_days', event.target.value)}
                />
              </div>
              {renderFieldIssues('archive_retention.device_evidence_retention_days')}
              <div className="setting-row">
                <div className="setting-info">
                  <label className="setting-label" htmlFor={fieldDomId('archive_retention.har_artifact_dir')}>HAR Artifact Directory</label>
                  <span id={fieldDescId('archive_retention.har_artifact_dir')} className="setting-desc">Optional runtime directory swept for retained browser HAR artifacts. Leave blank to use the controller default.</span>
                </div>
                <input id={fieldDomId('archive_retention.har_artifact_dir')} aria-describedby={fieldDescId('archive_retention.har_artifact_dir')} aria-label="HAR Artifact Directory"
                  className="settings-input"
                  type="text"
                  value={settings.archive_retention.har_artifact_dir ?? ''}
                  onChange={event => updateArchiveRetention('har_artifact_dir', event.target.value)}
                  placeholder="Controller default"
                />
              </div>
              <div className="settings-inline-actions">
                <button className="btn btn-secondary" type="button" onClick={planArchiveRetention} disabled={!canManageSystem || retentionDirty}>
                  Plan Retention
                </button>
                <button className="btn btn-ghost" style={{ color: 'var(--danger-text)' }} type="button" onClick={() => { void openApplyRetentionConfirm() }} disabled={!canManageSystem || retentionDirty || !archiveRetentionPlan?.summary.candidate_count}>
                  Apply Retention
                </button>
              </div>
              {retentionDirty && (
                <p className="setting-desc" role="status">
                  Save pending archive retention changes before previewing or applying a cleanup plan.
                </p>
              )}
              {archiveRetentionPlanStale && !retentionDirty && (
                <p className="setting-desc" role="status">
                  The saved retention policy changed after the last plan. Plan Retention again to preview what it would remove.
                </p>
              )}
              {archiveRetentionActionMessage && !archiveRetentionPlanStale && <p className="settings-notice" role="status" aria-live="polite">{archiveRetentionActionMessage}</p>}
              {archiveRetentionActionError && <p className="settings-error-inline" role="alert">{archiveRetentionActionError}</p>}
              {archiveRetentionPlan && (
                <div className="settings-release-list">
                  {archiveRetentionPlan.candidates.slice(0, 5).map(candidate => (
                    <div key={`${candidate.test_id}-${candidate.archive_path}`} className="settings-release-row">
                      <div className="settings-release-main">
                        <span>{candidate.test_id}</span>
                        <small>{candidate.policy_name || 'default'} / {candidate.artifact_type} / {candidate.compliance_class || 'standard'} / {candidate.reason || 'expired_by_policy'} / expired {new Date(candidate.expired_at).toLocaleDateString()}</small>
                      </div>
                      <span className="setting-value">{candidate.retention_days} days</span>
                    </div>
                  ))}
                  {archiveRetentionPlan.candidates.length > 5 && (
                    <p className="new-test-inline-note">{archiveRetentionPlan.candidates.length - 5} additional candidate{archiveRetentionPlan.candidates.length - 5 === 1 ? '' : 's'} hidden.</p>
                  )}
                  {archiveRetentionPlan.results?.length ? (
                    <p className="new-test-inline-note">{archiveRetentionPlan.summary.pruned_count} pruned / {archiveRetentionPlan.summary.failed_count} failed.</p>
                  ) : null}
                </div>
              )}
            </div>
            </fieldset>
              </div>
            </section>
          </div>
        </div>

        {<div
          id="settings-section-feature-access"
          className={sectionClass}
          hidden={activeSection !== 'feature-access'}
          style={{ order: getSectionOrder('feature-access') }}
        >
          {effectiveAuthAccessLoading ? <p role="status">Loading feature policy permissions…</p> : !canManageSystem ? <p role="alert">You do not have permission to manage domain feature policy.</p> : <FeatureAccessPanel
            ref={featureAccessRef}
            domains={domains}
            initialDomainId={activeDomain?.id}
            onDirtyChange={setFeatureAccessDirty}
            onSummaryChange={setFeatureAccessSummary}
          />}
        </div>}

        <div
          id="settings-section-domains"
          className={sectionClass}
          hidden={activeSection !== 'domains'}
          style={{ order: getSectionOrder('domains') }}
        >
          <fieldset className="settings-fieldset" disabled={policySaving} aria-label="domains policy controls">
          <div className="settings-group">
            <div className="settings-subsection">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">Domains</span>
                  <span className="setting-desc">Select the active tenancy boundary for repository projects and access scopes.</span>
                </div>
                <strong>{domains.length}</strong>
              </div>
              {domainReconciliationWarning && (
                <div className="settings-inline-actions" role="alert">
                  <span className="settings-error-inline">{domainReconciliationWarning.message}</span>
                  <button
                    className="btn btn-secondary btn-sm"
                    type="button"
                    onClick={() => void retryDomainReconciliation()}
                  >
                    Retry
                  </button>
                </div>
              )}
              {domains.length > 0 ? (
                <div className="settings-app-grid">
                  {domains.map(domain => {
                    const projectCount = projectCountByDomain.get(domain.id) || 0
                    return (
                      <button
                        key={domain.id}
                        type="button"
                        className={`settings-app-card ${selectedDomain?.id === domain.id ? 'active' : ''}`}
                        onClick={() => selectDomain(domain)}
                      >
                        <span>{domain.name}</span>
                        <small>{projectCount} project{projectCount === 1 ? '' : 's'} · {activeDomain?.id === domain.id ? 'Active workspace domain · Edit below' : 'Switch workspace domain'}</small>
                      </button>
                    )
                  })}
                </div>
              ) : (
                <p className="new-test-inline-note">No domains are available.</p>
              )}
              <div className="inline-create-row" style={{ gridTemplateColumns: 'minmax(0, 1fr) minmax(0, 1fr) auto' }}>
                <input
                  aria-label="New domain name"
                  className="settings-input"
                  value={newDomainName}
                  onChange={event => {
                    setNewDomainName(event.target.value)
                    setDomainActionError('')
                    setDomainActionMessage('')
                  }}
                  placeholder="Create domain, e.g. Retail"
                  disabled={!canManageDomains}
                />
                <input
                  className="settings-input"
                  value={newDomainDescription}
                  onChange={event => {
                    setNewDomainDescription(event.target.value)
                    setDomainActionError('')
                    setDomainActionMessage('')
                  }}
                  placeholder="Optional description"
                  aria-label="Domain description"
                  disabled={!canManageDomains}
                />
                <button
                  className="btn btn-secondary"
                  type="button"
                  // Resolve unsaved edits first: createDomain moves the domain
                  // cursor to the created domain, which would clobber a dirty
                  // rename draft and make the guard's later Save a no-op.
                  onClick={() => runGuarded(() => { void createDomain() })}
                  disabled={!newDomainName.trim() || !canManageDomains}
                >
                  Add domain
                </button>
              </div>
            </div>

            {selectedDomain && capabilityAllowed('manage_deployment_targets', false) && (
              <DomainDeploymentTargetCard
                key={selectedDomain.id}
                domainId={selectedDomain.id}
                domainName={selectedDomain.name}
                canManage={capabilityAllowed('manage_deployment_targets', false)}
              />
            )}

            <div className="setting-row">
              <div className="setting-info">
                <label className="setting-label" htmlFor="settings-domain-edit-name">Selected Domain</label>
                <span id={fieldDescId('domains.selected_name')} className="setting-desc">Rename the selected domain and maintain its administrative description.</span>
              </div>
              {selectedDomain ? (
                <>
                  <input id="settings-domain-edit-name" aria-describedby={fieldDescId('domains.selected_name')} aria-label="Selected Domain"
                    className="settings-input"
                    value={domainDraftName}
                    onChange={event => {
                      setDomainDraftName(event.target.value)
                      setDomainActionError('')
                      setDomainActionMessage('')
                    }}
                    placeholder="Domain name"
                    disabled={!canManageDomains}
                  />
                  <textarea
                    data-setting-field="domain.description"
                    className="settings-input"
                    value={domainDraftDescription}
                    onChange={event => {
                      setDomainDraftDescription(event.target.value)
                      setDomainActionError('')
                      setDomainActionMessage('')
                    }}
                    placeholder="Optional description"
                    aria-label="Domain description"
                    rows={3}
                    disabled={!canManageDomains}
                  />
                  {domainDraftValidationError && <p className="settings-error-inline">{domainDraftValidationError}</p>}
                  {!canManageDomains && <p className="settings-error-inline">Current session can view domains but cannot change them.</p>}
                  <div className="settings-inline-actions">
                    <button
                      className="btn btn-primary"
                      type="button"
                      onClick={saveDomain}
                      disabled={!domainHasUnsavedChanges || policySaving || Boolean(domainDraftValidationError) || !canManageDomains}
                    >
                      Save
                    </button>
                    <button className="btn btn-secondary" type="button" disabled={!domainHasUnsavedChanges || policySaving} onClick={discardDomainChanges}>Cancel</button>
                  </div>
                </>
              ) : (
                <p className="new-test-inline-note">Select a domain to edit it.</p>
              )}
            </div>

            <div className="setting-row">
              <div className="setting-info">
                <span className="setting-label">Delete Domain</span>
                <span className="setting-desc">Only non-default domains with no projects can be deleted.</span>
              </div>
              <div className="settings-inline-actions">
                <span className="setting-value">{selectedDomain?.name || 'No domain selected'}</span>
                <button
                  className="btn btn-danger-outline"
                  type="button"
                  onClick={() => selectedDomain && setConfirmDeleteDomain(selectedDomain)}
                  disabled={!selectedDomain || selectedDomain.id === 'default' || selectedDomainProjectCount > 0 || !canManageDomains}
                >
                  Delete
                </button>
              </div>
              {selectedDomain?.id === 'default' && <p className="new-test-inline-note">Default domain cannot be deleted.</p>}
              {selectedDomain && selectedDomain.id !== 'default' && selectedDomainProjectCount > 0 && (
                <p className="new-test-inline-note">
                  {selectedDomainProjectCount} project{selectedDomainProjectCount === 1 ? '' : 's'} must be moved or deleted first.
                </p>
              )}

            </div>
          </div>
          </fieldset>
        </div>

        <div
          id="settings-section-applications"
          className={sectionClass}
          hidden={activeSection !== 'applications'}
          style={{ order: getSectionOrder('applications') }}
        >
          <div className="settings-group">
            <div className="settings-subsection">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">Applications</span>
                  <span className="setting-desc">Select one to manage its releases and rename or remove it.</span>
                </div>
                <strong>{applications.length}</strong>
              </div>
              <div className="settings-app-grid">
                {applications.map(application => (
                  <button
                    key={application.id}
                    type="button"
                    className={`settings-app-card ${activeApplication?.id === application.id ? 'active' : ''}`}
                    onClick={() => selectApplication(application)}
                    disabled={Boolean(renamingApplicationId && renamingApplicationId !== application.id)}
                  >
                  <span>{application.name}</span>
                  <small>{application.id === activeApplication?.id ? 'Current application' : 'Switch context'}</small>
                </button>
              ))}
              </div>
              {applicationsLoading && <p className="new-test-inline-note" role="status">Loading applications…</p>}
              {applicationCleanupNotice && <p className="settings-notice" role="status">{applicationCleanupNotice}</p>}
              {(applicationReconciliationWarning || applicationsError) && (
                <div className="settings-inline-actions" role="alert">
                  <span className="settings-error-inline">{applicationReconciliationWarning?.message || applicationsError}</span>
                  <button className="btn btn-secondary btn-sm" type="button" onClick={() => void retryApplicationReconciliation()}>Retry</button>
                </div>
              )}
              {applicationCreateProjects.length > 0 ? (
                <div className="inline-create-row">
                  <FormField label="Application name" htmlFor="SettingsPage-newApplicationName"><input aria-label="Application catalog name"
                    className="settings-input"
                    value={newApplicationName}
                    onChange={event => {
                      const next = event.target.value
                      // Pin the draft to the workspace project on the first
                      // keystroke — unless the operator already chose a target
                      // in the select, which always wins and also survives
                      // clearing the name to retype it.
                      if (!newApplicationName.trim() && next.trim() && !newApplicationProjectId) setNewApplicationProjectId(activeProject?.id || '')
                      if (!next.trim() && !applicationProjectPinExplicitRef.current) setNewApplicationProjectId('')
                      setNewApplicationName(next)
                    }}
                    placeholder="Create application, e.g. ACC" id="SettingsPage-newApplicationName"
                  /></FormField>
                  <select
                    className="settings-input"
                    aria-label="Project for the new application"
                    value={applicationCreateProjectId}
                    onChange={event => {
                      applicationProjectPinExplicitRef.current = true
                      setNewApplicationProjectId(event.target.value)
                    }}
                  >
                    {/* A draft pinned before a domain switch names a project the
                        catalog no longer lists; show it rather than letting the
                        select silently display an unrelated option. */}
                    {!applicationCreateProjects.some(project => project.id === applicationCreateProjectId) && (
                      <option value={applicationCreateProjectId}>
                        {projects.find(project => project.id === applicationCreateProjectId)?.name || applicationCreateProjectId}
                      </option>
                    )}
                    {applicationCreateProjects.map(project => (
                      <option key={project.id} value={project.id}>{project.name}</option>
                    ))}
                  </select>
                  <button className="btn btn-secondary" type="button" onClick={createApplication} disabled={!newApplicationName.trim() || applicationCreateBusy}>
                    Add Application
                  </button>
                </div>
              ) : (
                <div className="settings-inline-actions">
                  <span className="new-test-inline-note">
                    {`No projects in ${selectedDomain?.name || 'this domain'} yet. Applications belong to a project.`}
                  </span>
                  {canManageProjects && (
                    <button
                      className="btn btn-secondary btn-sm"
                      type="button"
                      onClick={() => {
                        selectDestination('projects')
                      }}
                    >
                      Create a project
                    </button>
                  )}
                </div>
              )}
            </div>

            {activeApplication && (
              <div className="settings-subsection">
                <span className="setting-label">Application secrets</span>
                <p className="setting-desc">{`Secrets for ${activeApplication.name} are in Shared assets, beside the project's: `}<a href={sharedAssetsHrefWithReturn('secrets', currentHash, activeApplication.id)}>Open Secrets</a></p>
              </div>
            )}

            <div className="setting-row">
              <div className="setting-info">
                <span className="setting-label">Current Application</span>
                <span className="setting-desc">Rename or delete the selected application.</span>
              </div>
              <div className="settings-inline-actions">
                {renamingApplicationName !== null ? (
                  <>
                    <input aria-label="Current Application"
                      type="text"
                      className="settings-input"
                      value={renamingApplicationName}
                      onChange={e => setRenamingApplicationName(e.target.value)}
                      onKeyDown={e => {
                        if (e.key === 'Enter') confirmRenameApplication()
                        if (e.key === 'Escape') {
                          setRenamingApplicationId(null)
                          setRenamingApplicationName(null)
                          setRenamingApplicationOriginalName(null)
                          setRenamingApplicationUpdatedAt('')
                        }
                      }}
                    />
                    <button className="btn btn-primary" type="button" onClick={confirmRenameApplication}>Save</button>
                    <button className="btn btn-secondary" type="button" onClick={() => { setRenamingApplicationId(null); setRenamingApplicationName(null); setRenamingApplicationOriginalName(null); setRenamingApplicationUpdatedAt('') }}>Cancel</button>
                  </>
                ) : (
                  <>
                    <span className="setting-value">{activeApplication?.name || 'No application selected'}</span>
                    <button className="btn btn-secondary" type="button" onClick={startRenamingApplication} disabled={!activeApplication || !canManageProjects}>
                      Edit
                    </button>
                    <button className="btn btn-ghost" style={{ color: 'var(--danger-text)' }} type="button" onClick={() => setConfirmDeleteApp(true)} disabled={!activeApplication || !canManageProjects}>
                      Delete
                    </button>
                  </>
                )}
              </div>
            </div>

            <div className="settings-subsection">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">Releases</span>
                  <span className="setting-desc">Release families belong to the project and are joined to every application.</span>
                </div>
                <strong>{visibleManagedReleases.length}</strong>
              </div>
              {activeApplication && (
                <div className="inline-create-row">
                  <FormField label="Release name" htmlFor="SettingsPage-newReleaseName"><input
                    id="SettingsPage-newReleaseName"
                    aria-label="Release name"
                    className="settings-input"
                    value={newReleaseName}
                    onChange={event => {
                      setNewReleaseName(event.target.value)
                      setApplicationActionError('')
                    }}
                    placeholder="Create release, e.g. 2026.06"
                    disabled={!canManageProjects || releaseCreateBusy}
                  /></FormField>
                  <button
                    className="btn btn-secondary"
                    type="button"
                    onClick={() => { void createRelease() }}
                    disabled={!newReleaseName.trim() || !canManageProjects || releaseCreateBusy}
                  >
                    Create release
                  </button>
                </div>
              )}
              {visibleManagedReleases.length > 0 ? (
                <div className="settings-release-list">
                  {visibleManagedReleases.map(release => (
                    <div key={release.id} className={`settings-release-row ${!release.archived_at && activeRelease?.id === release.id ? 'active' : ''}`}>
                      <button
                        type="button"
                        className="settings-release-main"
                        onClick={() => selectRelease(release)}
                        disabled={Boolean(release.archived_at)}
                      >
                        <span>{release.name}</span>
                        <small>
                          {release.archived_at
                            ? `Archived ${new Date(release.archived_at).toLocaleDateString()}`
                            : activeRelease?.id === release.id
                              ? 'Current release'
                              : 'Set active release'}
                        </small>
                      </button>
                      <div className="settings-inline-actions">
                        {renamingReleaseId === release.id ? (
                          <>
                            <input
                              type="text"
                              className="settings-input"
                              aria-label={`Edit release ${release.name}`}
                              value={renamingReleaseName}
                              onChange={e => setRenamingReleaseName(e.target.value)}
                              onKeyDown={e => { if (e.key === 'Enter') confirmRenameRelease(); if (e.key === 'Escape') { setRenamingReleaseId(null); setRenamingReleaseName(''); setRenamingReleaseOriginalName(null); setRenamingReleaseApplicationId(null); setRenamingReleaseUpdatedAt(''); } }}
                            />
                            <button className="btn btn-primary" type="button" onClick={confirmRenameRelease}>Save</button>
                            <button className="btn btn-secondary" type="button" onClick={() => { setRenamingReleaseId(null); setRenamingReleaseName(''); setRenamingReleaseOriginalName(null); setRenamingReleaseApplicationId(null); setRenamingReleaseUpdatedAt(''); }}>Cancel</button>
                          </>
                        ) : (
                          <>
                            <button className="btn btn-secondary" type="button" disabled={!canManageProjects} onClick={() => runGuarded(() => startRenamingRelease(release))}>
                              Edit
                            </button>
                            {!release.archived_at && (
                              <button className="btn btn-secondary" type="button" disabled={!canManageProjects} onClick={() => setConfirmArchiveRelease({ id: release.id, name: release.name })}>
                                Archive
                              </button>
                            )}
                            <button className="btn btn-ghost" style={{ color: 'var(--danger-text)' }} type="button" disabled={!canManageProjects} onClick={() => setConfirmDeleteRelease({ id: release.id, name: release.name })}>
                              Delete
                            </button>
                          </>
                        )}
                      </div>
                    </div>
                  ))}
                </div>
              ) : (
                <p className="new-test-inline-note">No releases yet for this application.</p>
              )}
            </div>
          </div>
        </div>

        <div
          id="settings-section-projects"
          className={sectionClass}
          hidden={activeSection !== 'projects'}
          style={{ order: getSectionOrder('projects') }}
        >
          <fieldset className="settings-fieldset" disabled={policySaving} aria-label="projects policy controls">
          <div className="settings-subsection-layout">
            {renderSettingsSubnav(
              'Project settings categories',
              'settings-projects',
              PROJECT_SETTINGS_SUBSECTIONS,
              activeProjectSubsection,
              setActiveProjectSubsection,
              projectSubsectionSummaries,
              undefined,
              'projects',
            )}
            <section
              id="settings-projects-panel-catalog"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-projects-tab-catalog"
              hidden={activeProjectSubsection !== 'catalog'}
            >
              <div className="settings-group">
            <div className="settings-subsection">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">Projects</span>
                  <span className="setting-desc">Select a project to edit its name, manage its defaults, or delete it.</span>
                </div>
                <strong>{projects.length}</strong>
              </div>
              {projects.length > 0 ? (
                <div className="settings-app-grid">
                  {projects.map(project => (
                    <button
                      key={project.id}
                      type="button"
                      className={`settings-app-card ${selectedProject?.id === project.id ? 'active' : ''}`}
                      onClick={() => selectProject(project)}
                    >
                      <span>{project.name}</span>
                      <small>
                        {selectedProject?.id === project.id
                          ? 'Active workspace project · Edit below'
                          : `${project.settings?.redaction_rules?.length || 0} custom rule${project.settings?.redaction_rules?.length === 1 ? '' : 's'} · Switch workspace project`}
                      </small>
                    </button>
                  ))}
                </div>
              ) : (
                <p className="new-test-inline-note">No projects yet. Create one to organize applications, scripts and test runs.</p>
              )}
              <div className="inline-create-row">
                <FormField label="Project name" htmlFor="SettingsPage-newProjectName"><input
                  className="settings-input"
                  value={newProjectName}
                  onChange={event => {
                    const next = event.target.value
                    if (!newProjectName.trim() && next.trim()) setNewProjectDomainId(selectedDomain?.id || '')
                    if (!next.trim()) setNewProjectDomainId('')
                    setNewProjectName(next)
                  }}
                  placeholder="Create project, e.g. Customer Portal" id="SettingsPage-newProjectName"
                /></FormField>
                <button className="btn btn-secondary" type="button" onClick={createProject} disabled={!newProjectName.trim() || !canManageProjects}>
                  Add Project
                </button>
              </div>
            </div>
            {selectedProject && <section className="settings-subsection" aria-label="Edit selected project">
              <div className="setting-info"><span className="setting-label">Selected Project</span><span className="setting-desc">Edit the project name. Deleting a project also removes its applications, releases and associated assets.</span></div>
              <label className="scenario-field"><span>Project name</span><input id="settings-project-edit-name" aria-label="Edit project name" className="settings-input" value={projectDraftName} disabled={!canManageProjects || projectDeleteBusy} onChange={event => { setProjectDraftName(event.target.value); setProjectActionError(''); setProjectActionMessage('') }} /></label>
              {projectDraftValidationError && <p className="settings-error-inline" role="alert">{projectDraftValidationError}</p>}
              <div className="settings-inline-actions">
                <button className="btn btn-primary" type="button" disabled={!canManageProjects || !projectHasUnsavedChanges || !!projectDraftValidationError || policySaving || projectDeleteBusy} onClick={() => void saveProjectCompliance()}>Save</button>
                <button className="btn btn-secondary" type="button" disabled={!projectHasUnsavedChanges || policySaving || projectDeleteBusy} onClick={discardProjectChanges}>Cancel</button>
                <button className="btn btn-danger-outline" type="button" disabled={!canManageProjects || projectDeleteBusy} onClick={() => runGuarded(() => setConfirmDeleteProject(selectedProject))}>Delete</button>
              </div>
            </section>}
              </div>
            </section>

            {selectedProject ? (
              <>
                <section
                  id="settings-projects-panel-limits"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-projects-tab-limits"
                  hidden={activeProjectSubsection !== 'limits'}
                >
                  <div className="settings-group">
                <div className="settings-manager-summary">
                  <div>
                    <span className="setting-label">Active project: {selectedProject.name}</span>
                    <span className="setting-desc">Project limits and pool quotas below apply to the active workspace project.</span>
                  </div>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => (onDestinationChange ? selectDestination('projects') : runGuarded(() => setActiveProjectSubsection('catalog'), ['system-settings']))}
                  >
                    Rename or switch in Projects
                  </button>
                </div>

                <div className="settings-subsection">
                  <div className="settings-manager-summary">
                    <div>
                      <span className="setting-label">Project Limits</span>
                      <span className="setting-desc">Optional project-level caps that reject over-sized runs before execution starts.</span>
                    </div>
                    <strong>{selectedProject.name}</strong>
                  </div>

                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('project.max_concurrent_tests')}>Project Max Concurrent Tests</label>
                      <span id={fieldDescId('project.max_concurrent_tests')} className="setting-desc">Leave blank or set to 0 for no project-level concurrency cap.</span>
                    </div>
                    <input id={fieldDomId('project.max_concurrent_tests')} aria-describedby={fieldDescId('project.max_concurrent_tests')} aria-label="Project Max Concurrent Tests"
                      className="settings-input"
                      inputMode="numeric"
                      disabled={!canManageProjects}
                      value={projectDraftMaxConcurrentTests}
                      onChange={event => {
                        setProjectDraftMaxConcurrentTests(event.target.value)
                        setProjectActionError('')
                        setProjectActionMessage('')
                      }}
                      placeholder="Unlimited"
                    />
                  </div>

                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('project.max_vusers')}>Project Max VUsers</label>
                      <span id={fieldDescId('project.max_vusers')} className="setting-desc">Leave blank or set to 0 for no project-level VUser cap.</span>
                    </div>
                    <input id={fieldDomId('project.max_vusers')} aria-describedby={fieldDescId('project.max_vusers')} aria-label="Project Max VUsers"
                      className="settings-input"
                      inputMode="numeric"
                      disabled={!canManageProjects}
                      value={projectDraftMaxVUsers}
                      onChange={event => {
                        setProjectDraftMaxVUsers(event.target.value)
                        setProjectActionError('')
                        setProjectActionMessage('')
                      }}
                      placeholder="Unlimited"
                    />
                  </div>

                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('project.max_vusers_per_test')}>Project Max VUsers Per Test</label>
                      <span id={fieldDescId('project.max_vusers_per_test')} className="setting-desc">Reject any single test requesting more than this many VUsers. Blank or 0 = no per-test cap.</span>
                    </div>
                    <input id={fieldDomId('project.max_vusers_per_test')} aria-describedby={fieldDescId('project.max_vusers_per_test')} aria-label="Project Max VUsers Per Test"
                      className="settings-input"
                      inputMode="numeric"
                      disabled={!canManageProjects}
                      value={projectDraftMaxVUsersPerTest}
                      onChange={event => {
                        setProjectDraftMaxVUsersPerTest(event.target.value)
                        setProjectActionError('')
                        setProjectActionMessage('')
                      }}
                      placeholder="Unlimited"
                    />
                  </div>

                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('project.max_test_duration_minutes')}>Project Max Test Duration (minutes)</label>
                      <span id={fieldDescId('project.max_test_duration_minutes')} className="setting-desc">Reject any single test longer than this many minutes. Blank or 0 = no duration cap.</span>
                    </div>
                    <input id={fieldDomId('project.max_test_duration_minutes')} aria-describedby={fieldDescId('project.max_test_duration_minutes')} aria-label="Project Max Test Duration (minutes)"
                      className="settings-input"
                      inputMode="numeric"
                      disabled={!canManageProjects}
                      value={projectDraftMaxTestDurationMinutes}
                      onChange={event => {
                        setProjectDraftMaxTestDurationMinutes(event.target.value)
                        setProjectActionError('')
                        setProjectActionMessage('')
                      }}
                      placeholder="Unlimited"
                    />
                  </div>

                  {/* Pool quotas need the global pool list, a system-admin read. */}
                  {selectedProject && canManageSystem && (
                    <div data-setting-field="project.pool_quotas">
                      <ProjectPoolQuotasCard
                        ref={poolQuotaDraftRef}
                        project={selectedProject}
                        canManage={canManageProjects}
                        onUpdate={updateProject}
                        onDirtyChange={setPoolQuotaDraftDirty}
                        onEdit={clearProjectActionFeedback}
                        onUpdated={updated => {
                          commitSettingsProject(updated)
                          setProjectActionError('')
                        }}
                      />
                    </div>
                  )}
                </div>
                  </div>
                </section>

                <section
                  id="settings-projects-panel-github"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-projects-tab-github"
                  hidden={activeProjectSubsection !== 'github'}
                >
                  <div className="settings-group"><div className="settings-subsection"><h3>Effective source-control defaults</h3><p>Connection: {settings.github.enabled ? 'Enabled' : 'Disabled'} · Repository: {projectDraftGitHubDefaultRepo || settings.github.default_repo || 'Not configured'} ({projectDraftGitHubDefaultRepo ? 'project override' : 'deployment default'}) · Branch: {projectDraftGitHubDefaultBranch || settings.github.default_branch || 'Not configured'} ({projectDraftGitHubDefaultBranch ? 'project override' : 'deployment default'})</p><button type="button" className="btn btn-secondary" onClick={() => selectDestination('github')}>Manage GitHub connection</button><p>Project allowlists and approval rules apply in addition to these defaults.</p></div>
                <div className="settings-subsection">
                  <div className="settings-manager-summary" style={{ marginTop: 16 }}>
                    <div>
                      <span className="setting-label">GitHub Project Policy</span>
                      <span className="setting-desc">Repository, branch, path, and automation rules enforced by the controller for GitHub sync actions in this project.</span>
                    </div>
                    <span className={`script-health-token ${projectDraftGitHubEnabled ? 'healthy' : ''}`}>
                      {projectDraftGitHubEnabled ? 'enabled' : 'disabled'}
                    </span>
                  </div>
                  <div className="project-redaction-rule-grid">
                    <label className="project-redaction-rule-field" data-setting-field="project.github.enabled" style={{ flexDirection: 'row', alignItems: 'center', gap: 8 }}>
                      <input
                        type="checkbox"
                        checked={projectDraftGitHubEnabled}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubEnabled(event.target.checked)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                      />
                      <span>Enable policy</span>
                    </label>
                    <label className="project-redaction-rule-field" data-setting-field="project.github.allowed_repos">
                      <span>Allowed Repositories</span>
                      <input
                        className="settings-input"
                        value={projectDraftGitHubAllowedRepos}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubAllowedRepos(event.target.value)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                        placeholder="org/perf-scripts, org/team-*"
                      />
                    </label>
                    <label className="project-redaction-rule-field" data-setting-field="project.github.allowed_branches">
                      <span>Allowed Branches</span>
                      <input
                        className="settings-input"
                        value={projectDraftGitHubAllowedBranches}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubAllowedBranches(event.target.value)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                        placeholder="main, release/*"
                      />
                    </label>
                    <label className="project-redaction-rule-field" data-setting-field="project.github.path_template">
                      <span>Path Template</span>
                      <input
                        className="settings-input"
                        value={projectDraftGitHubPathTemplate}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubPathTemplate(event.target.value)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                        placeholder="apexload/scripts/{project}/{ref_key}.json"
                      />
                    </label>
                    <label className="project-redaction-rule-field" data-setting-field="project.github.default_repo">
                      <span>Default Repository</span>
                      <input
                        className="settings-input"
                        value={projectDraftGitHubDefaultRepo}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubDefaultRepo(event.target.value)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                        placeholder="org/perf-scripts"
                      />
                    </label>
                    <label className="project-redaction-rule-field" data-setting-field="project.github.default_branch">
                      <span>Default Branch</span>
                      <input
                        className="settings-input"
                        value={projectDraftGitHubDefaultBranch}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubDefaultBranch(event.target.value)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                        placeholder="main"
                      />
                    </label>
                    <label className="project-redaction-rule-field" data-setting-field="project.github.default_sync_directory">
                      <span>Default Sync Folder</span>
                      <input
                        className="settings-input"
                        value={projectDraftGitHubSyncDirectory}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubSyncDirectory(event.target.value)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                        placeholder="apexload/scripts"
                      />
                    </label>
                    <label className="project-redaction-rule-field" data-setting-field="project.github.automation_identity">
                      <span>Automation Identity</span>
                      <input
                        className="settings-input"
                        value={projectDraftGitHubAutomationIdentity}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubAutomationIdentity(event.target.value)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                        placeholder="apexload-bot"
                      />
                    </label>
                    <label className="project-redaction-rule-field" data-setting-field="project.github.app_installation_id">
                      <span>App Installation ID</span>
                      <input
                        className="settings-input"
                        inputMode="numeric"
                        value={projectDraftGitHubAppInstallation}
                        disabled={!canManageProjects}
                        onChange={event => {
                          setProjectDraftGitHubAppInstallation(event.target.value)
                          setProjectActionError('')
                          setProjectActionMessage('')
                        }}
                        placeholder="12345678"
                      />
                    </label>
                  </div>
                  <div className="settings-inline-actions" style={{ flexWrap: 'wrap', marginTop: 8 }}>
                    {([
                      ['Require PR', projectDraftGitHubRequirePR, setProjectDraftGitHubRequirePR, 'project.github.require_pull_request'],
                      ['Allow direct commit', projectDraftGitHubAllowDirect, setProjectDraftGitHubAllowDirect, 'project.github.allow_direct_commit'],
                      ['Allow import', projectDraftGitHubAllowImport, setProjectDraftGitHubAllowImport, 'project.github.allow_import'],
                      ['Allow push', projectDraftGitHubAllowPush, setProjectDraftGitHubAllowPush, 'project.github.allow_push'],
                      ['Bulk sync', projectDraftGitHubBulkSync, setProjectDraftGitHubBulkSync, 'project.github.bulk_sync_enabled'],
                      ['Webhook auto-sync', projectDraftGitHubAutoSync, setProjectDraftGitHubAutoSync, 'project.github.auto_sync_enabled'],
                      ['Publish checks', projectDraftGitHubChecks, setProjectDraftGitHubChecks, 'project.github.checks_enabled'],
                    ] as const).map(([label, checked, setter, fieldKey]) => (
                      <label key={label} className="project-redaction-rule-field" data-setting-field={fieldKey} style={{ flexDirection: 'row', alignItems: 'center', gap: 8, minWidth: 150 }}>
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={!canManageProjects}
                          onChange={event => {
                            setter(event.target.checked)
                            setProjectActionError('')
                            setProjectActionMessage('')
                          }}
                        />
                        <span>{label}</span>
                      </label>
                    ))}
                  </div>
                </div>
                  </div>
                </section>

                <section
                  id="settings-projects-panel-redaction"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-projects-tab-redaction"
                  hidden={activeProjectSubsection !== 'redaction'}
                >
                  <div className="settings-group">
                <div className="settings-subsection" data-setting-field="project.redaction_rules">
                  <div className="settings-manager-summary">
                    <div>
                      <span className="setting-label">{destinationTitle('redaction')}</span>
                      <span className="setting-desc">Each regex runs after the built-in scrubbing pass. Leave replacement empty to fall back to the engine default `[REDACTED]` token.</span>
                    </div>
                    <strong>{customRuleCount}</strong>
                  </div>
                  {projectDraftRules.length > 0 ? (
                    <div className="project-redaction-rule-list">
                      {projectDraftRules.map((rule, index) => (
                        <div key={`${selectedProject.id}-rule-${index}`} className="project-redaction-rule-card">
                          <div className="project-redaction-rule-header">
                            <strong>Rule {index + 1}</strong>
                            <button className="btn btn-ghost" type="button" disabled={!canManageProjects} onClick={() => removeProjectRule(index)}>
                              Remove
                            </button>
                          </div>
                          <div className="project-redaction-rule-grid">
                            <label className="project-redaction-rule-field">
                              <span>Name</span>
                              <input
                                className="settings-input"
                                disabled={!canManageProjects}
                                value={rule.name}
                                onChange={event => updateProjectRule(index, 'name', event.target.value)}
                                placeholder="Optional label"
                              />
                            </label>
                            <label className="project-redaction-rule-field">
                              <span>Replacement</span>
                              <input
                                className="settings-input"
                                disabled={!canManageProjects}
                                value={rule.replacement}
                                onChange={event => updateProjectRule(index, 'replacement', event.target.value)}
                                placeholder="Defaults to [REDACTED]"
                              />
                            </label>
                          </div>
                          <label className="project-redaction-rule-field">
                            <span>Regex Pattern</span>
                            <textarea
                              className="settings-input project-redaction-rule-pattern"
                              rows={3}
                              disabled={!canManageProjects}
                              value={rule.pattern}
                              onChange={event => updateProjectRule(index, 'pattern', event.target.value)}
                              placeholder="customer-[0-9]+"
                            />
                          </label>
                        </div>
                      ))}
                    </div>
                  ) : (
                    <p className="new-test-inline-note">No custom rules yet. Built-in header, token, SSN, MRN, and high-entropy redaction still applies.</p>
                  )}

                  <RedactionPreview key={selectedProject.id} rules={projectDraftRules} />
                  <div className="settings-inline-actions">
                    <button className="btn btn-secondary" type="button" onClick={addProjectRule} disabled={!canManageProjects}>
                      Add Rule
                    </button>
                  </div>
                </div>
                  </div>
                </section>

                <section
                  id="settings-projects-panel-analysis"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-projects-tab-analysis"
                  hidden={activeProjectSubsection !== 'analysis'}
                >
                  {activeSection === 'projects' && activeProjectSubsection === 'analysis' && (
                    <div className="settings-group">
                      <ProjectAnalysisSettingsPanel key={selectedProject.id} projectId={selectedProject.id} projectName={selectedProject.name} canEdit={canManageProjects || canManageSystem}
                        onSaved={analysis => commitSettingsProject({ ...selectedProject, settings: { ...selectedProject.settings, analysis } })} />
                      <ProjectTelemetryEvidenceCard
                        key={selectedProject.id}
                        project={selectedProject}
                        canEdit={capabilityAllowed('manage_tests')}
                        onUpdated={updated => {
                          commitSettingsProject(updated)
                        }}
                      />
                    </div>
                  )}
                </section>

                <section
                  id="settings-projects-panel-analysis-policies"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-projects-tab-analysis-policies"
                  hidden={activeProjectSubsection !== 'analysis-policies'}
                >
                  {/* Kept mounted (hidden), so a policy draft and its
                      unsaved-work guard survive a tab switch. */}
                  <AnalysisPoliciesPanel key={selectedProject.id} projectId={selectedProject.id} canEdit={canManageScripts || canManageProjects || canManageSystem} />
                </section>

                <section
                  id="settings-projects-panel-rca-mappings"
                  className="settings-subpanel"
                  role="tabpanel"
                  aria-labelledby="settings-projects-tab-rca-mappings"
                  hidden={activeProjectSubsection !== 'rca-mappings'}
                >
                  {activeSection === 'projects' && activeProjectSubsection === 'rca-mappings' && (
                    <LazyLoadBoundary title="The root-cause mappings could not be loaded.">
                      <Suspense fallback={<LoadingState what="root-cause mappings" inline />}>
                        <RcaMappings key={selectedProject.id} projectId={selectedProject.id} canEdit={canManageScripts || canManageProjects || canManageSystem} />
                        <h3>What metrics measure</h3>
                        <RcaMetricKinds key={`${selectedProject.id}-metrics`} projectId={selectedProject.id} canEdit={canManageScripts || canManageProjects || canManageSystem} />
                      </Suspense>
                    </LazyLoadBoundary>
                  )}
                </section>

                {activeProjectSubsection !== 'catalog' && activeProjectSubsection !== 'analysis-policies' && activeProjectSubsection !== 'rca-mappings' && activeProjectSubsection !== 'analysis' && (
                  <div className="settings-subsection settings-subsection-actions">
                    {projectDraftValidationError && <p className="settings-error-inline">{projectDraftValidationError}</p>}
                    {!canManageProjects && <p className="settings-error-inline">Current session can view this project but cannot change project governance.</p>}
                    <div className="settings-inline-actions">
                      <button
                        className="btn btn-primary"
                        type="button"
                        onClick={() => { void saveProjectGovernancePanel() }}
                        disabled={(!projectHasUnsavedChanges && !(activeProjectSubsection === 'limits' && poolQuotaDraftDirty)) || policySaving || (projectHasUnsavedChanges && Boolean(projectDraftValidationError)) || !canManageProjects}
                      >
                        {currentDestination.id === 'redaction' ? 'Save redaction rules' : 'Save Project Governance'}
                      </button>
                    </div>
                  </div>
                )}
              </>
            ) : (
              <div className="settings-subsection settings-empty-subpanel">
                <p className="new-test-inline-note">Select a project to edit its compliance defaults.</p>
              </div>
            )}
          </div>
          </fieldset>
        </div>

        <div
          id="settings-section-integrations"
          className={sectionClass}
          hidden={activeSection !== 'integrations'}
          style={{ order: getSectionOrder('integrations') }}
        >
          <div className="settings-subsection-layout">
            {renderSettingsSubnav(
              'Integration settings categories',
              'settings-integrations',
              INTEGRATION_SETTINGS_SUBSECTIONS,
              activeIntegrationSubsection,
              setActiveIntegrationSubsection,
              integrationSubsectionSummaries,
              undefined,
              'integrations',
            )}
            {activeSection === 'integrations' && activeIntegrationSubsection === 'elk-capture' && <section aria-label="Elastic test capture settings"><ELKConnectionsCard projectId={activeProject?.id} canManage={canManageSystem || canManageProjects} canApprovePrivateNetworks={canManageSystem} /></section>}
            {activeSection === 'integrations' && activeIntegrationSubsection === 'dynatrace-capture' && <section aria-label="Dynatrace test capture settings"><DynatraceConnectionsCard projectId={activeProject?.id} canManage={canManageSystem || canManageProjects} /></section>}
            {activeSection === 'integrations' && activeIntegrationSubsection === 'prometheus-capture' && <section aria-label="Prometheus test monitoring settings"><PrometheusConnectionsCard projectId={activeProject?.id} canManage={canManageSystem || canManageProjects} canApprovePrivateNetworks={canManageSystem} /></section>}
            {activeSection === 'integrations' && activeIntegrationSubsection === 'confluence' && (
              <section aria-label="Confluence publishing settings">
                <ConfluenceSystemSettingsCard
                  value={settings.confluence || {
                    enabled: true,
                    allow_data_center: true,
                    allow_cloud: true,
                    timeout_seconds: 30,
                    max_attachment_mb: 15,
                    allow_html_attachments: true,
                  }}
                  canEdit={canManageSystem && hasReadableSystemSettings}
                  loading={effectiveAuthAccessLoading || loading}
                  unavailable={!effectiveAuthAccessLoading && !loading && (!canReadSystemSettings || loadFailed)}
                  unavailableReason={
                    !canReadSystemSettings
                      ? 'Deployment governance summary requires system settings read access.'
                      : 'Deployment governance summary is unavailable until system settings load.'
                  }
                  hasUnsavedChanges={JSON.stringify(settings.confluence) !== JSON.stringify(savedSettings.confluence)}
                  saving={settingsMutationBusy}
                  onSave={() => void saveSettings()}
                  fieldIssues={field => (touchedFields[field] || saveAttempted) ? settingsIssuesForField(validationIssues, field) : []}
                  onFieldBlur={field => markFieldsTouched(field)}
                  onChange={(next) => {
                    setSettings(prev => ({ ...prev, confluence: next }))
                    setSaveMessage('')
                    setRequestError('')
                  }}
                />
                <ConfluenceConnectionsCard
                  projectId={activeProject?.id}
                  canManage={canManageSystem || canManageProjects}
                  canApprovePrivateNetworks={canManageSystem}
                  governanceKey={JSON.stringify(savedSettings.confluence ?? null)}
                />
              </section>
            )}
            <section
              id="settings-integrations-panel-library"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-integrations-tab-library"
              hidden={activeIntegrationSubsection !== 'library'}
            >
              <div className="settings-group">
            {activeSection === 'integrations' && activeIntegrationSubsection === 'library' && (
            <LibraryFederationPanel
              projects={projects}
              applications={applications}
              releases={releases}
              projectId={activeProject?.id}
              applicationId={activeApplication?.id}
              applicationName={activeApplication?.name}
              releaseId={activeRelease?.id}
              releaseName={activeRelease?.name}
              canEdit={canManageSystem}
            />
            )}
              </div>
            </section>

            <section
              id="settings-integrations-panel-github"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-integrations-tab-github"
              hidden={activeIntegrationSubsection !== 'github'}
            >
              <div className="settings-group">
            <GitHubIntegrationPanel
              canEdit={!formDisabled}
              value={settings.github}
              onChange={(next) => {
                setSettings((prev) => ({ ...prev, github: next }))
                setSaveMessage('')
                setRequestError('')
              }}
            />
              </div>
            </section>

            <section
              id="settings-integrations-panel-dashboards"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-integrations-tab-dashboards"
              hidden={activeIntegrationSubsection !== 'dashboards'}
            >
              <div className="settings-group">
                <p>Connect a datasource before importing a dashboard.</p><div className="settings-inline-actions"><button type="button" className="btn btn-secondary" onClick={() => selectDestination('grafana')}>Configure Grafana</button><button type="button" className="btn btn-secondary" onClick={() => selectDestination('prometheus')}>Configure Prometheus</button></div>
                <ImportedDashboardsPanel
                  resourceId={activeSection === 'integrations' && activeIntegrationSubsection === 'dashboards' ? resourceId : undefined}
                  projects={projects}
                  defaultProjectId={effectiveAuthAccessProjectId}
                  onProjectChange={(nextProjectId) => {
                    const nextProject = projects.find(project => project.id === nextProjectId) ?? null
                    if (!nextProject) return
                    applyProjectSelection(nextProject)
                    setActiveProject(nextProject)
                  }}
                  prometheusConfigured={(settings.grafana?.enabled && Boolean(settings.grafana.base_url.trim()) && Boolean(settings.grafana.service_account_token_env_var.trim())) || (settings.prometheus.enabled && settings.prometheus.base_url.trim() !== '')}
                  canEdit={canManageScripts || canManageProjects || canManageSystem}
                  canAdoptMonitorSource={canManageProjects || canManageSystem}
                />
              </div>
            </section>
            <fieldset className="settings-fieldset settings-integration-panels" disabled={formDisabled}>

            <section
              id="settings-integrations-panel-prometheus"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-integrations-tab-prometheus"
              hidden={activeIntegrationSubsection !== 'prometheus'}
            >
              <div className="settings-group">
                <div className="settings-subsection">
                  <div className="settings-manager-summary">
                    <div>
                      <span className="setting-label">APEX platform graphs</span>
                      <span className="setting-desc">Query the deployment Prometheus server for APEX controller and generator graphs. Configure project Prometheus test monitoring separately to retain target-system evidence.</span>
                    </div>
                    <strong>{settings.prometheus.enabled ? 'Enabled' : 'Disabled'}</strong>
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('prometheus.enabled')}>Enable APEX platform graphs</label>
                      <span id={fieldDescId('prometheus.enabled')} className="setting-desc">Shows the Prometheus graph category when the server URL is configured.</span>
                    </div>
                    <label className="settings-checkbox-label">
                      <input id={fieldDomId('prometheus.enabled')} aria-describedby={fieldDescId('prometheus.enabled')} aria-label="Enable APEX platform graphs"
                        type="checkbox"
                        checked={settings.prometheus.enabled}
                        onChange={event => updatePrometheus({ enabled: event.target.checked })}
                      />
                      <span>Enabled</span>
                    </label>
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('prometheus.base_url')}>Server URL</label>
                      <span id={fieldDescId('prometheus.base_url')} className="setting-desc">Backend-only Prometheus HTTP API base URL.</span>
                    </div>
                    <input id={fieldDomId('prometheus.base_url')} {...fieldAccessibility('prometheus.base_url', fieldDescId('prometheus.base_url'))} aria-label="Prometheus server URL"
                      className="settings-input cell-mono"
                      value={settings.prometheus.base_url}
                      onChange={event => updatePrometheus({ base_url: event.target.value })}
                      placeholder="http://prometheus:9090"
                    />
                    {renderFieldIssues('prometheus.base_url')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('prometheus.timeout_seconds')}>Timeout (seconds)</label>
                      <span id={fieldDescId('prometheus.timeout_seconds')} className="setting-desc">Maximum backend wait for each Prometheus query.</span>
                    </div>
                    <input id={fieldDomId('prometheus.timeout_seconds')} {...fieldAccessibility('prometheus.timeout_seconds', fieldDescId('prometheus.timeout_seconds'))} aria-label="Prometheus timeout (seconds)"
                      className="settings-input settings-input-number"
                      inputMode="numeric"
                      value={capacityFieldDrafts['prometheus.timeout_seconds'] ?? String(settings.prometheus.timeout_seconds)}
                      onChange={event => updatePrometheusTimeout(event.target.value)}
                    />
                    {renderFieldIssues('prometheus.timeout_seconds')}
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('prometheus.bearer_token_env_var')}>Bearer token environment variable</label>
                      <span id={fieldDescId('prometheus.bearer_token_env_var')} className="setting-desc">Name of the controller environment variable containing the Prometheus bearer token. The token itself is never stored.</span>
                    </div>
                    <input id={fieldDomId('prometheus.bearer_token_env_var')} aria-describedby={fieldDescId('prometheus.bearer_token_env_var')} aria-label="Prometheus bearer token environment variable"
                      className="settings-input cell-mono"
                      value={settings.prometheus.bearer_token_env_var || ''}
                      onChange={event => updatePrometheus({ bearer_token_env_var: event.target.value })}
                      placeholder="APEXLOAD_PROMETHEUS_TOKEN"
                    />
                  </div>
                  <div className="setting-row">
                    <div className="setting-info">
                      <label className="setting-label" htmlFor={fieldDomId('prometheus.allow_label_values')}>Resolve label_values() options</label>
                      <span id={fieldDescId('prometheus.allow_label_values')} className="setting-desc">Opt in to bounded, run-scoped datasource queries that populate variable pick-lists during import.</span>
                    </div>
                    <label className="settings-checkbox-label">
                      <input id={fieldDomId('prometheus.allow_label_values')} aria-describedby={fieldDescId('prometheus.allow_label_values')} aria-label="Resolve label_values() options" type="checkbox" checked={settings.prometheus.allow_label_values} onChange={event => updatePrometheus({ allow_label_values: event.target.checked })} />
                      <span>Allowed</span>
                    </label>
                  </div>
                </div>
              </div>
            <ConnectionDiagnostics provider="prometheus" revision={savedSettings.revision} saved={prometheusSaved} />
            </section>

            <section id="settings-integrations-panel-opensearch" className="settings-subpanel" role="tabpanel" aria-labelledby="settings-integrations-tab-opensearch" hidden={activeIntegrationSubsection !== 'opensearch'}><div className="settings-group"><div className="settings-subsection">
                  <div className="settings-manager-summary">
                    <div><span className="setting-label">OpenSearch traffic profiles</span><span className="setting-desc">Run guided, bounded date-histogram queries for production workload profiles.</span></div>
                    <strong>{settings.opensearch?.enabled ? 'Enabled' : 'Disabled'}</strong>
                  </div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('opensearch.enabled')}>Enable OpenSearch</label></div><label className="settings-checkbox-label"><input id={fieldDomId('opensearch.enabled')} aria-label="Enable OpenSearch" type="checkbox" checked={Boolean(settings.opensearch?.enabled)} onChange={event => updateOpenSearch({ enabled: event.target.checked })} /><span>Enabled</span></label></div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('opensearch.base_url')}>OpenSearch server URL</label><span id={fieldDescId('opensearch.base_url')} className="setting-desc">HTTPS is required for authenticated production connections.</span></div><input id={fieldDomId('opensearch.base_url')} aria-describedby={fieldDescId('opensearch.base_url')} className="settings-input cell-mono" aria-label="OpenSearch server URL" value={settings.opensearch?.base_url || ''} onChange={event => updateOpenSearch({ base_url: event.target.value })} placeholder="https://opensearch.example.com" /></div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('opensearch.username')}>Username</label></div><input id={fieldDomId('opensearch.username')} className="settings-input" aria-label="OpenSearch username" value={settings.opensearch?.username || ''} onChange={event => updateOpenSearch({ username: event.target.value })} /></div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('opensearch.password_env_var')}>Password environment variable</label><span id={fieldDescId('opensearch.password_env_var')} className="setting-desc">Store only the environment-variable name, never the password.</span></div><input id={fieldDomId('opensearch.password_env_var')} aria-describedby={fieldDescId('opensearch.password_env_var')} className="settings-input cell-mono" aria-label="OpenSearch password environment variable" value={settings.opensearch?.password_env_var || ''} onChange={event => updateOpenSearch({ password_env_var: event.target.value })} placeholder="APEXLOAD_OPENSEARCH_PASSWORD" /></div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('opensearch.bearer_token_env_var')}>Bearer token environment variable</label><span id={fieldDescId('opensearch.bearer_token_env_var')} className="setting-desc">Mutually exclusive with username/password authentication.</span></div><input id={fieldDomId('opensearch.bearer_token_env_var')} aria-describedby={fieldDescId('opensearch.bearer_token_env_var')} className="settings-input cell-mono" aria-label="OpenSearch bearer token environment variable" value={settings.opensearch?.bearer_token_env_var || ''} onChange={event => updateOpenSearch({ bearer_token_env_var: event.target.value })} placeholder="APEXLOAD_OPENSEARCH_TOKEN" /></div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('opensearch.timeout_seconds')}>OpenSearch timeout (seconds)</label></div><input id={fieldDomId('opensearch.timeout_seconds')} {...fieldAccessibility('opensearch.timeout_seconds')} className="settings-input settings-input-number" aria-label="OpenSearch timeout (seconds)" inputMode="numeric" value={capacityFieldDrafts['opensearch.timeout_seconds'] ?? String(settings.opensearch?.timeout_seconds ?? 10)} onChange={event => updateOpenSearchTimeout(event.target.value)} />{renderFieldIssues('opensearch.timeout_seconds')}</div>
</div></div><ConnectionDiagnostics provider="opensearch" revision={savedSettings.revision} saved={openSearchSaved} />
            </section>
            <section id="settings-integrations-panel-grafana" className="settings-subpanel" role="tabpanel" aria-labelledby="settings-integrations-tab-grafana" hidden={activeIntegrationSubsection !== 'grafana'}><div className="settings-group"><div className="settings-subsection">
                  <div className="settings-manager-summary">
                    <div><span className="setting-label">Grafana datasource proxy</span><span className="setting-desc">Route imported panels through Grafana using their datasource UIDs.</span></div>
                    <strong>{settings.grafana?.enabled ? 'Enabled' : 'Disabled'}</strong>
                  </div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('grafana.enabled')}>Enable Grafana proxy</label></div><label className="settings-checkbox-label"><input id={fieldDomId('grafana.enabled')} aria-label="Enable Grafana proxy" type="checkbox" checked={Boolean(settings.grafana?.enabled)} onChange={event => updateGrafana({ enabled: event.target.checked })} /><span>Enabled</span></label></div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('grafana.base_url')}>Grafana server URL</label></div><input id={fieldDomId('grafana.base_url')} {...fieldAccessibility('grafana.base_url')} className="settings-input cell-mono" aria-label="Grafana server URL" value={settings.grafana?.base_url || ''} onChange={event => updateGrafana({ base_url: event.target.value })} placeholder="https://grafana.example.com" />{renderFieldIssues('grafana.base_url')}</div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('grafana.service_account_token_env_var')}>Service-account token environment variable</label></div><input id={fieldDomId('grafana.service_account_token_env_var')} className="settings-input cell-mono" aria-label="Grafana service-account token environment variable" value={settings.grafana?.service_account_token_env_var || ''} onChange={event => updateGrafana({ service_account_token_env_var: event.target.value })} onBlur={() => markFieldsTouched('grafana.base_url')} placeholder="APEXLOAD_GRAFANA_TOKEN" /></div>
                  <div className="setting-row"><div className="setting-info"><label className="setting-label" htmlFor={fieldDomId('grafana.timeout_seconds')}>Grafana timeout (seconds)</label></div><input id={fieldDomId('grafana.timeout_seconds')} {...fieldAccessibility('grafana.timeout_seconds')} className="settings-input settings-input-number" aria-label="Grafana timeout (seconds)" inputMode="numeric" value={capacityFieldDrafts['grafana.timeout_seconds'] ?? String(settings.grafana?.timeout_seconds ?? 10)} onChange={event => updateGrafanaTimeout(event.target.value)} />{renderFieldIssues('grafana.timeout_seconds')}</div>
</div></div><ConnectionDiagnostics provider="grafana" revision={savedSettings.revision} saved={grafanaSaved} />
            </section>
            <section
              id="settings-integrations-panel-powerbi"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-integrations-tab-powerbi"
              hidden={activeIntegrationSubsection !== 'powerbi'}
            >
              <div className="settings-group">
                <PowerBIIntegrationPanel
                  canEdit={!formDisabled}
                  hasUnsavedChanges={JSON.stringify(settings.powerbi) !== JSON.stringify(savedSettings.powerbi)}
                  fieldIssues={field => (ALWAYS_VISIBLE_ISSUE_FIELDS.has(field) || touchedFields[field] || saveAttempted) ? settingsIssuesForField(validationIssues, field) : []}
                  onFieldBlur={field => markFieldsTouched(field)}
                  value={settings.powerbi || { enabled: false }}
                  onChange={(next) => {
                    setSettings((prev) => ({ ...prev, powerbi: next }))
                    setSaveMessage('')
                    setRequestError('')
                  }}
                />
              </div>
            </section>

            <section
              id="settings-integrations-panel-ai-agent"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-integrations-tab-ai-agent"
              hidden={activeIntegrationSubsection !== 'ai-agent'}
            >
              <div className="settings-group">
                <AIAgentIntegrationPanel
                  canEdit={!formDisabled}
                  hasUnsavedChanges={JSON.stringify(settings.ai_agent) !== JSON.stringify(savedSettings.ai_agent)}
                  fieldIssues={field => (isIssueAlwaysVisible(field) || touchedFields[field] || saveAttempted) ? settingsIssuesForField(validationIssues, field) : []}
                  onFieldBlur={field => markFieldsTouched(field)}
                  value={settings.ai_agent || DEFAULT_SETTINGS.ai_agent!}
                  onChange={(next) => {
                    setSettings(prev => ({ ...prev, ai_agent: next }))
                    setSaveMessage('')
                    setRequestError('')
                  }}
                  onCredentialsChanged={(hasStoredKey) => {
                    setSettings(prev => ({
                      ...prev,
                      ai_agent: { ...(prev.ai_agent || DEFAULT_SETTINGS.ai_agent!), has_stored_api_key: hasStoredKey },
                    }))
                    setSavedSettings(prev => ({
                      ...prev,
                      ai_agent: { ...(prev.ai_agent || DEFAULT_SETTINGS.ai_agent!), has_stored_api_key: hasStoredKey },
                    }))
                  }}
                />
              </div>
            </section>

            <section
              id="settings-integrations-panel-notifications"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-integrations-tab-notifications"
              hidden={activeIntegrationSubsection !== 'notifications'}
            >
              <div className="settings-group">
            <div className="settings-subsection">
              <div className="settings-manager-summary">
                <div>
                  <span className="setting-label">{destinationTitle('notifications')}</span>
                  <span className="setting-desc">Send Slack, Microsoft Teams, Dynatrace Events API or Grafana annotation notifications when tests, load phases or telemetry health change state.</span>
                </div>
                <strong>{notificationWebhookCount}</strong>
              </div>

              {settings.notifications.webhooks.length > 0 ? (
                <div className="settings-notification-webhook-list">
                  {settings.notifications.webhooks.map((webhook, index) => (
                    <div className="settings-notification-webhook-card" key={index}>
                      <div className="project-redaction-rule-header">
                        <div>
                          <strong>{webhook.name?.trim() || `Webhook ${index + 1}`}</strong>
                          <p className="setting-desc">Choose all events or an explicit selection. To pause delivery, disable the route.</p>
                        </div>
                        <button className="btn btn-sm btn-ghost" type="button" onClick={() => removeNotificationWebhook(index)}>
                          Remove
                        </button>
                      </div>

                      <div className="project-redaction-rule-grid">
                        <label className="project-redaction-rule-field" data-setting-field="notifications.webhooks.name" data-setting-row-index={index}>
                          <span>Webhook Name</span>
                          <input
                            className="settings-input"
                            value={webhook.name || ''}
                            onChange={event => updateNotificationWebhook(index, { name: event.target.value })}
                            placeholder="Perf Alerts"
                          />
                        </label>
                        <div>
                          <label className="project-redaction-rule-field" data-setting-field="notifications.webhooks.format" data-setting-row-index={index}>
                            <span>Format</span>
                            <select
                              {...fieldAccessibility(`notifications.webhooks.${index}.format`)}
                              className="settings-select"
                              value={webhook.format}
                              onChange={event => updateNotificationWebhook(index, { format: event.target.value as DashboardSystemSettings['notifications']['webhooks'][number]['format'] })}
                            >
                              {NOTIFICATION_FORMAT_OPTIONS.map(option => (
                                <option key={option.value} value={option.value}>{option.label}</option>
                              ))}
                            </select>
                          </label>
                          {renderFieldIssues(`notifications.webhooks.${index}.format`)}
                        </div>
                      </div>

                      <div>
                        <label className="project-redaction-rule-field" data-setting-field="notifications.webhooks.url" data-setting-row-index={index}>
                          <span>Destination URL</span>
                          <input
                            {...fieldAccessibility(
                              `notifications.webhooks.${index}.url`,
                              webhook.url_redacted ? fieldDescId(`notifications.webhooks.${index}.url`) : undefined,
                            )}
                            className="settings-input"
                            value={webhook.url}
                            onChange={event => updateNotificationWebhook(index, { url: event.target.value, url_redacted: undefined })}
                            placeholder={webhook.format === 'dynatrace' ? 'https://{environment}.live.dynatrace.com/api/v2/events/ingest' : webhook.format === 'grafana' ? 'https://grafana.example.com/api/annotations' : 'https://hooks.slack.com/services/...'}
                          />
                        </label>
                        {webhook.url_redacted && (
                          <p id={fieldDescId(`notifications.webhooks.${index}.url`)} className="setting-desc">
                            Destination URL path and query are hidden for non-administrators.
                          </p>
                        )}
                        {renderFieldIssues(`notifications.webhooks.${index}.url`)}
                      </div>

                      {webhook.format === 'grafana' && (
                        <div>
                          <label className="project-redaction-rule-field" data-setting-field="notifications.webhooks.api_token" data-setting-row-index={index}>
                            <span>Grafana service account token</span>
                            <input
                              {...fieldAccessibility(`notifications.webhooks.${index}.api_token`)}
                              className="settings-input"
                              type="password"
                              value={webhook.api_token || ''}
                              onChange={event => updateNotificationWebhook(index, { api_token: event.target.value, has_api_token: webhook.has_api_token })}
                              placeholder={webhook.has_api_token ? 'Configured; enter a new token to rotate' : 'glsa_...'}
                            />
                            <span>{webhook.has_api_token ? 'A token is configured and hidden. Enter a new value only when rotating it.' : 'Token is write-only and will not be shown after saving. Annotations are tagged apexload and run:<id>.'}</span>
                          </label>
                          {renderFieldIssues(`notifications.webhooks.${index}.api_token`)}
                        </div>
                      )}

                      {webhook.format === 'dynatrace' && (
                        <div className="project-redaction-rule-grid">
                          <div>
                            <label className="project-redaction-rule-field" data-setting-field="notifications.webhooks.api_token" data-setting-row-index={index}>
                              <span>Dynatrace API Token</span>
                              <input
                                {...fieldAccessibility(`notifications.webhooks.${index}.api_token`)}
                                className="settings-input"
                                type="password"
                                value={webhook.api_token || ''}
                                onChange={event => updateNotificationWebhook(index, { api_token: event.target.value, has_api_token: webhook.has_api_token })}
                                placeholder={webhook.has_api_token ? 'Configured; enter a new token to rotate' : 'dt0c01...'}
                              />
                              <span>{webhook.has_api_token ? 'A token is configured and hidden. Enter a new value only when rotating it.' : 'Token is write-only and will not be shown after saving.'}</span>
                              {webhook.api_token && (
                                <button
                                  className="btn btn-sm btn-ghost"
                                  type="button"
                                  onClick={() => updateNotificationWebhook(index, { api_token: '' })}
                                >
                                  Clear Entry
                                </button>
                              )}
                            </label>
                            {renderFieldIssues(`notifications.webhooks.${index}.api_token`)}
                          </div>
                          <div>
                            <label className="project-redaction-rule-field" data-setting-field="notifications.webhooks.timeout_minutes" data-setting-row-index={index}>
                              <span>Event Timeout (minutes)</span>
                              <input
                                {...fieldAccessibility(`notifications.webhooks.${index}.timeout_minutes`)}
                                className="settings-input"
                                type="number"
                                min="0"
                                max="360"
                                value={webhook.timeout_minutes ?? ''}
                                onChange={event => updateNotificationWebhook(index, {
                                  timeout_minutes: event.target.value.trim() === '' ? undefined : Number(event.target.value),
                                })}
                                placeholder="15"
                              />
                            </label>
                            {renderFieldIssues(`notifications.webhooks.${index}.timeout_minutes`)}
                          </div>
                          <label className="project-redaction-rule-field project-redaction-rule-field-wide" data-setting-field="notifications.webhooks.entity_selector" data-setting-row-index={index}>
                            <span>Entity Selector</span>
                            <input
                              className="settings-input"
                              value={webhook.entity_selector || ''}
                              onChange={event => updateNotificationWebhook(index, { entity_selector: event.target.value })}
                              placeholder="type(SERVICE),entityName.equals(CheckoutService)"
                            />
                          </label>
                        </div>
                      )}

                      <NotificationDiagnostics format={webhook.format} index={index} revision={savedSettings.revision} saved={notificationsSaved && webhook.enabled} eventType={webhook.events?.[0]} />
                      <div className="project-redaction-rule-field" data-setting-field="notifications.webhooks.events" data-setting-row-index={index}>
                        <label className="project-redaction-rule-field"><span>Event selection</span><select className="settings-select" value={webhook.events?.length ? 'selected' : 'all'} onChange={event => updateNotificationWebhook(index, { events: event.target.value === 'all' ? [] : ['test_failed'] })}><option value="all">All events</option><option value="selected">Selected events</option></select></label>
                        <p>{webhook.events?.length ? `${webhook.events.length} selected events. Keep at least one event selected, or choose All events.` : 'All current and future event types will be delivered.'}</p>
                        <span>Webhook Event Filters</span>
                        <div className="settings-notification-webhook-events">
                          {NOTIFICATION_EVENT_OPTIONS.map(option => (
                            <label key={`${webhook.url}-${index}-${option.value}`} className="settings-notification-webhook-event">
                              <input
                                type="checkbox"
                                checked={!webhook.events?.length || webhook.events.includes(option.value)}
                                disabled={!webhook.events?.length || (webhook.events.length === 1 && webhook.events.includes(option.value))}
                                onChange={event => updateNotificationWebhookEvents(index, option.value, Boolean(event.target.checked))}
                                data-testid={`notification-webhook-${index}-event-${option.value}`}
                              />
                              <span>{option.label}</span>
                            </label>
                          ))}
                        </div>
                      </div>

                      <div className="setting-row">
                        <div className="setting-info">
                          <label className="setting-label" htmlFor={fieldDomId(`notifications.webhooks.${index}.enabled`)}>Enabled</label>
                          <span id={fieldDescId(`notifications.webhooks.${index}.enabled`)} className="setting-desc">Disable the target without removing the stored destination.</span>
                        </div>
                        <label className="settings-checkbox-label">
                          <input id={fieldDomId(`notifications.webhooks.${index}.enabled`)} aria-describedby={fieldDescId(`notifications.webhooks.${index}.enabled`)} aria-label={`Enable notification route ${index + 1}`}
                            type="checkbox"
                            checked={webhook.enabled}
                            onChange={event => updateNotificationWebhook(index, { enabled: event.target.checked })}
                          />
                          <span>Enabled</span>
                        </label>
                      </div>
                    </div>
                  ))}
                </div>
              ) : (
                <p className="new-test-inline-note">No webhook destinations configured yet.</p>
              )}

              <div className="settings-inline-actions">
                <button className="btn btn-secondary" type="button" data-setting-add="notifications.webhooks" onClick={addNotificationWebhook}>
                  Add Webhook
                </button>
              </div>
            </div>
              </div>
            </section>

            <section
              id="settings-integrations-panel-admin-support"
              className="settings-subpanel"
              role="tabpanel"
              aria-labelledby="settings-integrations-tab-admin-support"
              hidden={activeIntegrationSubsection !== 'admin-support'}
            >
              {activeIntegrationSubsection === 'admin-support' && (
              <div className="settings-group">
                <LazyLoadBoundary title="The admin support settings panel could not be loaded.">
                <Suspense fallback={<LoadingState what="admin support settings" inline />}>
                <AdminSupportSettingsPanel
                  canEdit={canManageSystem && !authorityWritesHeld}
                  canManage={canManageSystem}
                  savedRevision={savedSettings.revision}
                  hasUnsavedChanges={JSON.stringify(settings.admin_support) !== JSON.stringify(savedSettings.admin_support)}
                  fieldIssues={field => (isIssueAlwaysVisible(field) || touchedFields[field] || saveAttempted) ? settingsIssuesForField(validationIssues, field) : []}
                  onFieldBlur={field => markFieldsTouched(field)}
                  value={settings.admin_support || DEFAULT_SETTINGS.admin_support!}
                  selectedResourceId={activeIntegrationSubsection === 'admin-support' ? resourceId : undefined}
                  onSelectResourceId={(nextResourceId) => {
                    onDestinationChangeRef.current?.('admin-support', undefined, {
                      preserveDraft: true,
                      resourceId: nextResourceId ?? null,
                    })
                  }}
                  onChange={(next) => {
                    setSettings(prev => ({ ...prev, admin_support: next }))
                    setSaveMessage('')
                    setRequestError('')
                  }}
                  onCredentialsChanged={(patch) => {
                    const applyCredentialPatch = (base: DashboardSystemSettings['admin_support']) => {
                      const current = base || DEFAULT_SETTINGS.admin_support!
                      const activeSource = patch.has_stored_webhook_url
                        ? 'stored'
                        : current.has_env_webhook_url
                          ? 'env'
                          : 'none'
                      const secretSource = current.entra_auth_mode === 'workload_identity'
                        ? (current.workload_identity_available ? 'workload_identity' : 'none')
                        : patch.has_stored_client_secret
                          ? 'stored'
                          : current.has_env_client_secret
                            ? 'env'
                            : 'none'
                      return {
                        ...current,
                        has_stored_webhook_url: patch.has_stored_webhook_url,
                        has_stored_client_secret: patch.has_stored_client_secret,
                        webhook_host: patch.webhook_host,
                        active_source: activeSource,
                        client_secret_source: secretSource,
                      }
                    }
                    setSettings(prev => ({
                      ...prev,
                      admin_support: applyCredentialPatch(prev.admin_support),
                    }))
                    setSavedSettings(prev => ({
                      ...prev,
                      admin_support: applyCredentialPatch(prev.admin_support),
                    }))
                  }}
                />
                </Suspense>
                </LazyLoadBoundary>
              </div>
              )}
            </section>
            </fieldset>
          </div>
        </div>
          </div>

          <section className="settings-section-footer settings-danger-zone" aria-label="Deployment factory reset" hidden={currentDestination.id !== 'platform'}>
            <div className="settings-danger-zone-copy">
              <h3>Danger zone · Reset deployment configuration</h3>
              <p className="setting-desc">
                Restores all deployment-wide settings to factory defaults across Controller &amp; runtime, Authentication, Import &amp; schedule policies, Alert &amp; stop policies, Capacity &amp; standing allocations, Archive &amp; HAR retention, and Platform integrations. Restart the controller afterwards if endpoint or auth mode values change.
              </p>
            </div>
            <button className="btn btn-danger-outline btn-sm" type="button" onClick={() => setConfirmingResetAll(true)} disabled={!canManageSystem || settingsMutationBusy}>
              Reset All Settings to Defaults
            </button>
          </section>
        </div>
        {accessSettings ? (
          <AccessRightRail
            hasDetailsTab={currentDestination.id === 'audit'}
            detailsSlot={currentDestination.id === 'audit' && selectedAuditEvent ? (
              <AuditEventDetailsCard
                event={selectedAuditEvent}
                projects={installationProjects}
                domains={domains}
                ariaLabel="Selected audit event details"
              />
            ) : null}
            detailsEmptyTitle="No audit event selected"
            detailsEmptyHint="Select an audit event to inspect timestamp, actor, target resource, and metadata."
            detailsFocusTrigger={auditDetailsFocusTrigger}
            destinationId={currentDestination.id}
            scopeLabel={destinationScopeLabel}
            persistenceText={headingPersistenceHelpText}
            accessText={rightRailAccessText}
            selectedField={selectedFieldTarget}
            onClearSelection={() => setSelectedFieldTarget(null)}
            onJumpToSetting={handleJumpToSetting}
            collapsed={activeRightRailCollapsed}
            onToggleCollapsed={toggleRightRailCollapsed}
            authStatus={authStatus}
            canManageSystem={canManageSystem}
            canReadSystemSettings={canReadSystemSettings}
            canAccessSecurityPolicies={canViewSecurityPolicies}
            canManageProjects={canManageProjects}
            canUseUsers={canUseUsers}
            canManageUserLifecycle={canManageUserLifecycle}
            canManageServiceAccounts={canManageServiceAccounts}
            canViewUserActivity={canViewUserActivity}
            canViewAudit={canViewAudit}
            accessCounts={accessCounts}
            settings={!effectiveAuthAccessLoading && !canManageSystem && (!canReadSystemSettings || loadFailed) ? undefined : settings}
            savedSettings={!effectiveAuthAccessLoading && !canManageSystem && (!canReadSystemSettings || loadFailed) ? undefined : savedSettings}
            loading={effectiveAuthAccessLoading ? true : (!canManageSystem && !canReadSystemSettings ? false : loading)}
            loadFailed={effectiveAuthAccessLoading ? false : (!canManageSystem && !canReadSystemSettings ? false : loadFailed)}
            selectedDomain={selectedDomain}
            selectedProject={selectedProject}
            projectDraftRules={projectDraftRules}
            featureSummary={featureAccessSummary}
            auditEventCount={currentDestination.id === 'audit' && canViewAudit && auditSettled && !auditLoading && !auditLoadFailed ? auditEventCount : undefined}
            activityFilters={auditFiltersForRail ? {
              actorSubject: auditFiltersForRail.actorSubject,
              actorType: auditFiltersForRail.actorType,
              domainID: auditFiltersForRail.domainID,
              projectID: auditFiltersForRail.projectID,
              action: auditFiltersForRail.action,
              outcome: auditFiltersForRail.status,
              createdAfter: auditFiltersForRail.createdAfter,
              createdBefore: auditFiltersForRail.createdBefore,
            } : undefined}
          />
        ) : (
          <SettingsRightRail
            hasDetailsTab={destination?.resource === 'database'}
            detailsSlot={databaseDetailSlot}
            detailsEmptyTitle="No row selected"
            detailsEmptyHint="Select Show on any table row to inspect its columns and references."
            detailsFocusTrigger={databaseDetailsFocusTrigger}
            mode="workspace"
            destinationId={currentDestination.id}
            scopeLabel={destinationScopeLabel}
            persistenceText={headingPersistenceHelpText}
            accessText={rightRailAccessText}
            selectedField={selectedFieldTarget}
            onClearSelection={() => setSelectedFieldTarget(null)}
            onJumpToSetting={handleJumpToSetting}
            collapsed={activeRightRailCollapsed}
            onToggleCollapsed={toggleRightRailCollapsed}
            theme={theme}
            authStatus={authStatus}
            canManageSystem={canManageSystem}
            settings={!effectiveAuthAccessLoading && !canManageSystem && (!canReadSystemSettings || loadFailed) ? undefined : settings}
            savedSettings={!effectiveAuthAccessLoading && !canManageSystem && (!canReadSystemSettings || loadFailed) ? undefined : savedSettings}
            capacityFieldDrafts={capacityFieldDrafts}
            loading={effectiveAuthAccessLoading ? true : (!canManageSystem && !canReadSystemSettings ? false : loading)}
            loadFailed={effectiveAuthAccessLoading ? false : (!canManageSystem && !canReadSystemSettings ? false : loadFailed)}
            selectedDomain={selectedDomain}
            domainDraftName={domainDraftName}
            domainDraftDescription={domainDraftDescription}
            selectedProject={selectedProject}
            projects={projects}
            fleetPools={fleetPools}
            projectDraftName={projectDraftName}
            projectDraftMaxConcurrentTests={projectDraftMaxConcurrentTests}
            projectDraftMaxVUsers={projectDraftMaxVUsers}
            projectDraftMaxVUsersPerTest={projectDraftMaxVUsersPerTest}
            projectDraftMaxTestDurationMinutes={projectDraftMaxTestDurationMinutes}
            projectDraftRules={projectDraftRules}
            poolQuotaDraftDirty={poolQuotaDraftDirty}
            projectDraftGitHubEnabled={projectDraftGitHubEnabled}
            projectDraftGitHubAllowedRepos={projectDraftGitHubAllowedRepos}
            projectDraftGitHubAllowedBranches={projectDraftGitHubAllowedBranches}
            projectDraftGitHubPathTemplate={projectDraftGitHubPathTemplate}
            projectDraftGitHubDefaultRepo={projectDraftGitHubDefaultRepo}
            projectDraftGitHubDefaultBranch={projectDraftGitHubDefaultBranch}
            projectDraftGitHubSyncDirectory={projectDraftGitHubSyncDirectory}
            projectDraftGitHubAutomationIdentity={projectDraftGitHubAutomationIdentity}
            projectDraftGitHubAppInstallation={projectDraftGitHubAppInstallation}
            projectDraftGitHubRequirePR={projectDraftGitHubRequirePR}
            projectDraftGitHubAllowDirect={projectDraftGitHubAllowDirect}
            projectDraftGitHubAllowImport={projectDraftGitHubAllowImport}
            projectDraftGitHubAllowPush={projectDraftGitHubAllowPush}
            projectDraftGitHubBulkSync={projectDraftGitHubBulkSync}
            projectDraftGitHubAutoSync={projectDraftGitHubAutoSync}
            projectDraftGitHubChecks={projectDraftGitHubChecks}
          />
        )}
      </div>

      <SettingsConfirmDialog open={!authorityWritesHeld && Boolean(confirmDeleteDomain)} title="Delete Domain" confirmLabel={domainDeleteBusy ? 'Deleting…' : 'Delete Domain'} confirmDisabled={domainDeleteBusy || !canManageDomains} onCancel={() => { if (!domainDeleteBusy) setConfirmDeleteDomain(null) }} onConfirm={() => { if (canWriteAtThisAuthority() && confirmDeleteDomain) void deleteDomain(confirmDeleteDomain) }}>
        <p>Permanently delete domain <strong>{confirmDeleteDomain?.name}</strong>? Only empty, non-default domains can be deleted.</p>
        {domainActionError && <p role="alert">{domainActionError}</p>}
      </SettingsConfirmDialog>
      <SettingsConfirmDialog open={!authorityWritesHeld && Boolean(confirmDeleteProject)} title="Delete Project" confirmLabel={projectDeleteBusy ? 'Deleting…' : 'Delete Project'} confirmDisabled={projectDeleteBusy || !canManageProjects} onCancel={() => { if (!projectDeleteBusy) setConfirmDeleteProject(null) }} onConfirm={() => {
        if (!canWriteAtThisAuthority() || !confirmDeleteProject || projectDeleteBusyRef.current || !canManageProjects) return
        const target = confirmDeleteProject
        projectDeleteBusyRef.current = true
        setProjectDeleteBusy(true)
        setProjectActionError('')
        const removeDeletedProject = (result: DeleteEntityResponse) => {
          committedProjectsRef.current.delete(target.id)
          setProjects(previous => previous.filter(project => project.id !== target.id))
          setConfirmDeleteProject(null)
          setProjectActionMessage(`Deleted project ${target.name}.${result.external_secret_cleanup_required ? ' External secrets were retained and require administrator cleanup.' : ''}`)
        }
        void deleteProjectInContext(target.id).then(result => {
          removeDeletedProject(result)
        /* The provider reconciles active workspace selection after deletion. */
        }).catch(error => {
          const partial = error instanceof ApiError ? error.payload as Partial<DeleteEntityResponse> | undefined : undefined
          if (partial?.deleted === target.id) removeDeletedProject(partial as DeleteEntityResponse)
          setProjectActionError(getErrorMessage(error, 'Unable to delete project'))
        }).finally(() => { projectDeleteBusyRef.current = false; setProjectDeleteBusy(false) })

      }}>
        <p>Permanently delete project <strong>{confirmDeleteProject?.name}</strong>, including its applications, releases, scripts, scenarios and test results?</p>
        <p>This action cannot be undone. Active runs may prevent deletion.</p>
        {projectActionError && <p role="alert" className="settings-error-inline">{projectActionError}</p>}
      </SettingsConfirmDialog>
      <SettingsConfirmDialog
        open={!authorityWritesHeld && confirmDeleteApp}
        title="Delete Application"
        confirmLabel="Delete Application"
        onCancel={() => setConfirmDeleteApp(false)}
        onConfirm={deleteApplication}
      >
        <p>Permanently delete <strong>{activeApplication?.name}</strong>? All associated releases and test results will also be removed.</p>
        <p style={{ color: 'var(--danger-text)', fontWeight: 600 }}>This action cannot be undone.</p>
      </SettingsConfirmDialog>

      <SettingsConfirmDialog
        open={!authorityWritesHeld && Boolean(confirmDeleteRelease)}
        title="Delete Release"
        confirmLabel="Delete Release"
        onCancel={() => setConfirmDeleteRelease(null)}
        onConfirm={() => {
          if (confirmDeleteRelease) void deleteRelease(confirmDeleteRelease.id, confirmDeleteRelease.name)
        }}
      >
        <p>Permanently delete release <strong>{confirmDeleteRelease?.name}</strong>?</p>
        <p style={{ color: 'var(--danger-text)', fontWeight: 600 }}>This action cannot be undone.</p>
      </SettingsConfirmDialog>

      <SettingsConfirmDialog
        open={!authorityWritesHeld && Boolean(confirmArchiveRelease)}
        title="Archive Release"
        confirmLabel="Archive Release"
        confirmClassName="btn btn-primary"
        onCancel={() => setConfirmArchiveRelease(null)}
        onConfirm={() => {
          if (confirmArchiveRelease) void archiveRelease(confirmArchiveRelease.id, confirmArchiveRelease.name)
        }}
      >
        <p>Archive release <strong>{confirmArchiveRelease?.name}</strong>? Archived releases are read-only and cannot be used for new tests.</p>
      </SettingsConfirmDialog>

      <SettingsConfirmDialog
        open={!authorityWritesHeld && confirmApplyRetention}
        title="Apply Archive Retention"
        confirmLabel="Apply Retention"
        confirmDisabled={
          applyRetentionCheck?.status !== 'ready'
          || applyRetentionCheck.policyKey !== savedArchiveRetentionPolicyKey
          || retentionDirty
          || !applyRetentionCheck.plan.summary.candidate_count
        }
        onCancel={closeApplyRetentionConfirm}
        onConfirm={() => { if (canWriteAtThisAuthority()) void applyArchiveRetention() }}
      >
        {applyRetentionCheck?.status === 'loading' && (
          <p role="status">Re-checking which archives the saved retention policy would remove…</p>
        )}
        {applyRetentionCheck?.status === 'error' && (
          <p className="settings-error-inline" role="alert">{applyRetentionCheck.message}. Close this dialog and plan again.</p>
        )}
        {applyRetentionCheck?.status === 'ready' && (() => {
          const count = applyRetentionCheck.plan.summary.candidate_count
          const changed = applyRetentionCheck.previousCount !== null && applyRetentionCheck.previousCount !== count
          return (
            <>
              {changed && (
                <p role="status">The plan changed since the last preview ({applyRetentionCheck.previousCount} before, {count} now).</p>
              )}
              {count > 0
                ? <p>Apply archive retention pruning under the saved policy? This will permanently remove {count} archive{count === 1 ? '' : 's'}.</p>
                : <p>The saved retention policy no longer matches any archives. Nothing will be removed.</p>}
            </>
          )
        })()}
        <p style={{ color: 'var(--danger-text)', fontWeight: 600 }}>This action cannot be undone.</p>
      </SettingsConfirmDialog>


      <SettingsConfirmDialog
        open={!authorityWritesHeld && confirmingResetAll}
        title="Reset All Settings"
        confirmLabel="Reset All Settings"
        confirmDisabled={settingsMutationBusy}
        onCancel={() => setConfirmingResetAll(false)}
        onConfirm={() => { if (canWriteAtThisAuthority()) void resetSettings() }}
      >
        <p>This immediately overwrites all deployment-wide settings across every subsystem with factory defaults:</p>
        <ul>
          <li>Controller &amp; runtime (API endpoint, concurrency, intervals, client promotion &amp; downloads)</li>
          <li>Authentication &amp; Access Control mode (OIDC, trusted headers, local login)</li>
          <li>Import credential policy &amp; schedule defaults</li>
          <li>Alert &amp; stop policies and telemetry latency budgets</li>
          <li>Capacity source, generator planning profile &amp; standing allocations</li>
          <li>Archive &amp; HAR retention policies</li>
          <li>Platform integrations (GitHub, Prometheus, OpenSearch, Grafana, Power BI, AI agent, Notifications)</li>
        </ul>
        <p style={{ color: 'var(--danger-text)', fontWeight: 600 }}>This action cannot be undone.</p>
      </SettingsConfirmDialog>
    </div>
    </>
  )
}
