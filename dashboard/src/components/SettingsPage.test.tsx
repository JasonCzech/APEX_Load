// @vitest-environment jsdom

import { StrictMode, act, useContext, useEffect, useState, type ReactElement } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import SettingsPage from './SettingsPage'
import { commitGuardedNavigation } from '../guardedNavigation'
import { reconcileSettingsProjectSnapshots } from './settingsProjectCatalog'
import type { WailsDesktopBridge } from '../desktop/desktopBridge'
import type { Application, DashboardAuthEffectiveAccessResource, Domain, GitHubActionsPolicy, GitHubProjectPolicy, Project, ProjectSettings } from '../types'
import { useActiveTopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import { NavigationGuardRegisterContext, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { ApiError } from '../hooks/apiClient'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const { downloadBlobMock } = vi.hoisted(() => ({
  downloadBlobMock: vi.fn(),
}))

const apiMock = {
  getAuthEffectiveAccess: vi.fn(),
  getAuthEffectiveAccessForPrincipal: vi.fn(),
  getAuthAccessMatrix: vi.fn(),
  getAuthPolicy: vi.fn(),
  getAuthDiagnostics: vi.fn(),
  getAuthRoleCatalog: vi.fn(),
  listAuthUsers: vi.fn(),
  getAuthUserActivity: vi.fn(),
  downloadAuthUserActivity: vi.fn(),
  listAuthServiceAccounts: vi.fn(),
  createAuthServiceAccount: vi.fn(),
  updateAuthServiceAccount: vi.fn(),
  rotateAuthServiceAccount: vi.fn(),
  deleteAuthServiceAccount: vi.fn(),
  listAuthAuditEvents: vi.fn(),
  downloadAuthAuditEvents: vi.fn(),
  getSystemSettings: vi.fn(),
  getHealth: vi.fn(),
  getSystemInventory: vi.fn(),
  getControllerInstances: vi.fn(),
  getUsageAccounting: vi.fn(),
  listUsageAccountingSnapshots: vi.fn(),
  captureUsageAccountingSnapshot: vi.fn(),
  downloadUsageAccounting: vi.fn(),
  updateSystemSettings: vi.fn(),
  planArchiveRetention: vi.fn(),
  applyArchiveRetention: vi.fn(),
  listDataPools: vi.fn(),
  getDataPool: vi.fn(),
  createDataPool: vi.fn(),
  updateDataPool: vi.fn(),
  deleteDataPool: vi.fn(),
  createDataPoolRow: vi.fn(),
  updateDataPoolRow: vi.fn(),
  deleteDataPoolRow: vi.fn(),
  importDataPoolRows: vi.fn(),
  exportDataPoolRows: vi.fn(),
  listTests: vi.fn(),
  listProjectSecrets: vi.fn(),
  getProjectSecretUsage: vi.fn(),
  createProjectSecrets: vi.fn(),
  rotateProjectSecret: vi.fn(),
  listApplicationSecrets: vi.fn(),
  getApplicationSecretStatuses: vi.fn(),
  getApplicationSecretUsage: vi.fn(),
}
const apiProviderState = vi.hoisted(() => ({ current: undefined as unknown }))

const applicationApiMock = {
  listApplications: vi.fn(),
  listReleases: vi.fn(),
  createRelease: vi.fn(),
  updateApplication: vi.fn(),
  deleteApplication: vi.fn(),
  updateRelease: vi.fn(),
  archiveRelease: vi.fn(),
  deleteRelease: vi.fn(),
}

const projectApiMock = {
  listProjects: vi.fn(),
  createProject: vi.fn(),
  updateProject: vi.fn(),
  deleteProject: vi.fn(),
  listFolders: vi.fn(),
  createFolder: vi.fn(),
  updateFolder: vi.fn(),
  deleteFolder: vi.fn(),
}

const repositoryApiMock = {
  listDomains: vi.fn(),
  createDomain: vi.fn(),
  updateDomain: vi.fn(),
  deleteDomain: vi.fn(),
  getDomainFeatures: vi.fn(),
  updateDomainFeatures: vi.fn(),
}

const applicationContextMock = {
  applications: [],
  applicationsLoading: false,
  applicationsError: '',
  releases: [],
  activeApplication: null,
  activeRelease: null,
  setActiveApplication: vi.fn(),
  setActiveRelease: vi.fn(),
  removeApplication: vi.fn(),
  removeRelease: vi.fn(),
  refreshApplications: vi.fn(),
  refreshReleases: vi.fn(),
  createAndSelectApplication: vi.fn(),
}

// SettingsPage reads its project catalog from this context, which App provides
// already filtered to the active domain — it no longer calls listProjects.
const projectContextMock = {
  projects: [{ id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }] as Project[],
  projectsError: '',
  activeProject: { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' } as Project | null,
  setActiveProject: vi.fn(),
  createAndSelectProject: vi.fn(),
  updateProject: vi.fn(),
  deleteProject: vi.fn(),
}

// Seeds the project catalog SettingsPage renders. It reads ProjectContext, which
// App provides already filtered to the active domain; listProjects is still
// stubbed for the tests that assert on the API surface itself.
function seedProjectCatalog(projects: Project[]) {
  projectContextMock.projects = projects
  projectApiMock.listProjects.mockResolvedValue({ projects, count: projects.length })
}

const fleetApiMock = {
  listFleetPools: vi.fn(),
  listGeneratorMetadata: vi.fn(async () => ({ generators: [], count: 0 })),
  getProvisioner: vi.fn(async () => ({ name: 'none', can_provision: false, description: 'Provisioning disabled' })),
  listProvisionRequests: vi.fn(async () => ({ provisioning_requests: [], count: 0 })),
}

const clustersApiMock = {
  listClusters: vi.fn(async () => ({ clusters: [], count: 0 })),
  getClusterCapacity: vi.fn(),
}

vi.mock('./DatabaseBrowserPage', () => ({
  default: ({
    canManage,
    initialTable,
    onDetailSlotChange,
    onDetailOpen,
  }: {
    canManage: boolean
    initialTable?: string
    onDetailSlotChange?: (slot: unknown) => void
    onDetailOpen?: () => void
  }) => (
    <>
      <p data-testid="database-browser">browser canManage={String(canManage)} table={initialTable}</p>
      {onDetailOpen && (
        <button
          type="button"
          data-testid="database-open-row-detail"
          onClick={() => {
            onDetailSlotChange?.(<div data-testid="mock-database-detail">Row details: sample row</div>)
            onDetailOpen()
          }}
        >
          Inspect mock row
        </button>
      )}
    </>
  ),
}))

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiProviderState.current,
}))

vi.mock('../hooks/api/useFleetApi', () => ({
  useFleetApi: () => fleetApiMock,
}))

vi.mock('../hooks/api/useClustersApi', () => ({
  useClustersApi: () => clustersApiMock,
}))

vi.mock('../hooks/api/useApplicationApi', () => ({
  useApplicationApi: () => applicationApiMock,
}))

vi.mock('../hooks/api/useProjectApi', () => ({
  useProjectApi: () => projectApiMock,
}))

vi.mock('../hooks/api/useRepositoryApi', () => ({
  useRepositoryApi: () => repositoryApiMock,
}))

vi.mock('../hooks/useApplication', () => ({
  useApplication: () => applicationContextMock,
}))

vi.mock('../hooks/useProject', () => ({
  useProject: () => projectContextMock,
}))

vi.mock('../utils/fileUtils', () => ({
  downloadBlob: downloadBlobMock,
}))

const defaultDomain: Domain = {
  id: 'default',
  name: 'Default Domain',
  description: 'Default migrated domain',
  created_at: '2026-05-01T00:00:00Z',
  updated_at: '2026-05-01T00:00:00Z',
}

const retailDomain: Domain = {
  id: 'domain-retail',
  name: 'Retail',
  description: 'Retail apps',
  created_at: '2026-05-02T00:00:00Z',
  updated_at: '2026-05-02T00:00:00Z',
}

function domainAccessResources(canManageDomains = true): DashboardAuthEffectiveAccessResource[] {
  return [
    {
      id: 'domains_and_application_repository',
      name: 'Domains and Application Repository',
      description: 'Domain tenancy.',
      operations: [
        { id: 'view_domains', label: 'View domains', allowed: true, grant_source: 'global' },
        { id: 'manage_domains', label: 'Manage domains', allowed: canManageDomains, grant_source: canManageDomains ? 'global' : undefined },
      ],
    },
  ]
}

function SettingsPageDomainHarness({ initialDomains = [defaultDomain, retailDomain] }: { initialDomains?: Domain[] }) {
  const [domains, setDomains] = useState<Domain[]>(initialDomains)
  const [activeDomain, setActiveDomain] = useState<Domain | null>(initialDomains[0] || null)

  const refreshDomains = async (preferredId?: string) => {
    const response = await repositoryApiMock.listDomains()
    const nextDomains: Domain[] = response.domains || []
    const nextActive = nextDomains.find(domain => domain.id === preferredId)
      || nextDomains.find(domain => domain.id === activeDomain?.id)
      || nextDomains[0]
      || null
    setDomains(nextDomains)
    setActiveDomain(nextActive)
    return nextDomains
  }

  return (
    <SettingsPage
      theme="dark"
      onThemeChange={vi.fn()}
      domains={domains}
      activeDomain={activeDomain}
      onDomainChange={setActiveDomain}
      onDomainsRefresh={refreshDomains}
    />
  )
}

function SettingsTopbarHarness() {
  const contribution = useActiveTopbarContribution()
  const visibleSecondaryActions = (contribution?.secondaryActions || []).filter(action => !action.hidden)
  const visiblePrimaryActions = (contribution?.primaryActions || []).filter(action => !action.hidden)

  return (
    <div data-testid="settings-topbar">
      {contribution?.titleNode || <span>{contribution?.title}</span>}
      {contribution?.controls}
      {visibleSecondaryActions.map(action => (
        <button key={action.id} type="button" disabled={action.disabled} onClick={action.onClick}>
          {action.label}
        </button>
      ))}
      {visiblePrimaryActions.map(action => (
        <button key={action.id} type="button" disabled={action.disabled} onClick={action.onClick}>
          {action.label}
        </button>
      ))}
    </div>
  )
}

// Settings and Access UI state persisted in localStorage; both hooks clear it so
// no test inherits another's stored navigation.
const SETTINGS_LOCAL_STORAGE_KEYS = [
  'apexload.settings.section',
  'apexload.settings.sectionOrder',
  'apexload.settings.focusSection',
  'apexload.settings.focusSubsection',
  'apexload.settings.generalSubsection',
  'apexload.settings.governanceSubsection',
  'apexload.settings.capacitySubsection',
  'apexload.settings.projectSubsection',
  'apexload.settings.projectId',
  'apexload.settings.integrationSubsection',
  'apexload.settings.rightRailCollapsed',
  'apexload.settings.rightRailTab',
  'apexload.access.rightRailCollapsed',
  'apexload.access.rightRailTab',
]

function clearSettingsLocalStorage() {
  for (const key of SETTINGS_LOCAL_STORAGE_KEYS) window.localStorage.removeItem(key)
}

function renderWithSettingsTopbar(testRoot: Root, page: ReactElement) {
  testRoot.render(
    <TopbarContributionProvider>
      <SettingsTopbarHarness />
      {page}
    </TopbarContributionProvider>,
  )
}

describe('SettingsPage', () => {
  let container: HTMLDivElement
  let root: Root
  type BridgeWindow = typeof window & { go?: { main?: { App?: WailsDesktopBridge } } }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    window.sessionStorage.clear()
    clearSettingsLocalStorage()
    delete (window as BridgeWindow).go
    projectContextMock.activeProject = { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    projectContextMock.setActiveProject.mockReset()
    projectContextMock.createAndSelectProject.mockReset()
    projectContextMock.updateProject.mockReset()
    projectContextMock.deleteProject.mockReset()
    projectContextMock.updateProject.mockImplementation(
      (projectID: string, project: unknown) => projectApiMock.updateProject(projectID, project),
    )
    Object.assign(applicationContextMock, {
      applications: [],
      applicationsLoading: false,
      applicationsError: '',
      releases: [],
      activeApplication: null,
      activeRelease: null,
    })
    apiProviderState.current = apiMock
    fleetApiMock.listFleetPools.mockReset()
    fleetApiMock.listFleetPools.mockResolvedValue({ fleet_pools: [], count: 0 })
    fleetApiMock.listGeneratorMetadata.mockReset()
    fleetApiMock.listGeneratorMetadata.mockResolvedValue({ generators: [], count: 0 })
    fleetApiMock.getProvisioner.mockReset()
    fleetApiMock.getProvisioner.mockResolvedValue({ name: 'none', can_provision: false, description: 'Provisioning disabled' })
    fleetApiMock.listProvisionRequests.mockReset()
    fleetApiMock.listProvisionRequests.mockResolvedValue({ provisioning_requests: [], count: 0 })
    clustersApiMock.listClusters.mockReset()
    clustersApiMock.listClusters.mockResolvedValue({ clusters: [], count: 0 })
    clustersApiMock.getClusterCapacity.mockReset()

    apiMock.getSystemSettings.mockResolvedValue({
      revision: `ss-${'a'.repeat(64)}`,
      general: {
        api_endpoint: ':8080',
        max_concurrent_tests: 10,
        metrics_interval_seconds: 1,
        usage_snapshot_interval_seconds: 3600,
      },
      thresholds: {
        max_error_rate_pct: undefined,
        max_p99_latency_ms: undefined,
        max_avg_server_processing_ms: undefined,
        max_avg_transfer_ms: undefined,
      },
      capacity_planning: {
        headroom_pct: 20,
        generator: {
          cpu_cores: 4,
          memory_mb: 8192,
          network_mbps: 1000,
          max_vusers: 10000,
        },
        availability: {
          source: 'configured',
          configured_available_generators: 1,
        },
      },
      archive_retention: {
        enabled: true,
        default_retention_days: 45,
        policies: [],
      },
      schedule_defaults: {
        approval_policy: 'auto',
        missed_run_policy: 'skip',
        blackout_start_time: '',
        blackout_end_time: '',
        availability_start_time: '',
        availability_end_time: '',
      },
      notifications: {
        webhooks: [],
      },
      auth: {
        mode: 'dev',
        provider_name: '',
        login_url: '',
        logout_url: '',
        user_header: 'X-Auth-Request-User',
        name_header: 'X-Auth-Request-Name',
        email_header: 'X-Auth-Request-Email',
        roles_header: 'X-APEXLoad-Roles',
        project_roles_header: 'X-APEXLoad-Project-Roles',
      },
      github: {
        enabled: false,
        client_id: '',
        client_secret_env_var: 'APEXLOAD_GITHUB_CLIENT_SECRET',
        app_id: 0,
        app_slug: '',
        app_private_key_env_var: 'APEXLOAD_GITHUB_APP_PRIVATE_KEY',
        app_private_key_file: '',
        webhook_secret_env_var: 'APEXLOAD_GITHUB_WEBHOOK_SECRET',
        pat_env_var: '',
        automation_mode: 'app_oauth_pat',
        checks_enabled: false,
        api_base_url: 'https://api.github.com',
        web_base_url: 'https://github.com',
        ca_cert_file: '',
        tls_insecure_skip_verify: false,
        scopes: ['repo'],
        default_repo: '',
        default_branch: 'main',
        path_template: 'apexload/scripts/{project}/{ref_key}.json',
      },
      prometheus: {
        enabled: false,
        base_url: '',
        timeout_seconds: 5,
      },
    })
    apiMock.getAuthRoleCatalog.mockResolvedValue({
      provider_model: 'upstream_gateway',
      roles: [
        {
          id: 'system_admin',
          name: 'System Admin',
          scope: 'global',
          description: 'Full platform administration across settings, projects, and executions.',
          capabilities: ['Manage global settings', 'Create and delete projects'],
        },
        {
          id: 'project_admin',
          name: 'Project Admin',
          scope: 'global_or_project',
          description: 'Govern a project\'s assets, quotas, and execution lifecycle.',
          capabilities: ['Manage project governance'],
        },
      ],
    })
    apiMock.getAuthAccessMatrix.mockResolvedValue({
      version: 'trusted_headers_v1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: 'Controller-wide settings, infrastructure inventory, and global observer surfaces.',
          operations: [
            {
              id: 'view_system',
              label: 'View settings and inventory',
              global_roles: ['viewer', 'editor', 'project_admin', 'system_admin'],
            },
            {
              id: 'manage_system',
              label: 'Update system settings',
              global_roles: ['system_admin'],
            },
          ],
        },
      ],
    })
    // /auth/policy folds the role catalog + access matrix; SettingsPage now uses it.
    apiMock.getAuthPolicy.mockImplementation(async () => {
      const [roles, matrix] = await Promise.all([apiMock.getAuthRoleCatalog(), apiMock.getAuthAccessMatrix()])
      return { provider_model: roles.provider_model, version: matrix.version, roles: roles.roles, resources: matrix.resources }
    })
    apiMock.getAuthDiagnostics.mockResolvedValue({
      enabled: false,
      mode: 'dev',
      provider_model: 'development_bypass',
      ready: true,
      summary: 'Development bypass is active. Switch to Trusted Headers or Native OIDC before production use.',
      checks: [
        {
          id: 'development_bypass',
          label: 'Development Bypass',
          status: 'info',
          summary: 'APEX Load is running with local auth bypass enabled.',
          detail: 'All requests are allowed locally until you switch to Trusted Headers or Native OIDC.',
        },
      ],
    })
    apiMock.listAuthServiceAccounts.mockResolvedValue({
      service_accounts: [
        {
          id: 'svc-1',
          name: 'Nightly CI',
          description: 'Runs nightly smoke coverage',
          active: true,
          global_roles: ['viewer'],
          project_roles: { 'project-1': ['editor'] },
          scopes: ['automation:*'],
          created_at: '2026-05-16T00:00:00Z',
          updated_at: '2026-05-16T00:00:00Z',
        },
      ],
      count: 1,
    })
    apiMock.listAuthAuditEvents.mockResolvedValue({
      events: [
        {
          id: 'audit-1',
          action: 'system.settings.update',
          actor_type: 'dev_mode',
          actor_subject: 'dev-mode',
          actor_display_name: 'Development Mode',
          resource_type: 'system_settings',
          resource_id: 'global',
          status: 'success',
          created_at: '2026-05-16T01:00:00Z',
        },
      ],
      count: 1,
    })
    apiMock.downloadAuthAuditEvents.mockResolvedValue(new Blob(['id,action\n'], { type: 'text/csv' }))
    apiMock.listAuthUsers.mockResolvedValue({ users: [], count: 0, limit: 50, offset: 0 })
    apiMock.getAuthEffectiveAccessForPrincipal.mockResolvedValue({ principal_type: 'user', principal_id: '', resources: [] })
    apiMock.getAuthUserActivity.mockResolvedValue({ events: [], has_more: false })
    apiMock.downloadAuthUserActivity.mockResolvedValue(new Blob(['id,action\n'], { type: 'text/csv' }))
    apiMock.createAuthServiceAccount.mockResolvedValue({
      service_account: {
        id: 'svc-2',
        name: 'Release Automation',
        description: 'Runs release checks',
        active: true,
        global_roles: ['editor'],
        project_roles: {},
        scopes: ['automation:*'],
        created_at: '2026-05-16T02:00:00Z',
        updated_at: '2026-05-16T02:00:00Z',
      },
      api_key: 'srk_test_key',
    })
    apiMock.updateAuthServiceAccount.mockResolvedValue({})
    apiMock.rotateAuthServiceAccount.mockResolvedValue({
      service_account: {
        id: 'svc-1',
        name: 'Nightly CI',
        description: 'Runs nightly smoke coverage',
        active: true,
        global_roles: ['viewer'],
        project_roles: { 'project-1': ['editor'] },
        scopes: ['automation:*'],
        created_at: '2026-05-16T00:00:00Z',
        updated_at: '2026-05-16T03:00:00Z',
      },
      api_key: 'srk_rotated_key',
    })
    apiMock.deleteAuthServiceAccount.mockResolvedValue({ deleted: 'svc-1' })
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'tests_and_scenarios',
          name: 'Tests and Scenarios',
          description: 'Scenario definitions, queued runs, live controls, archives, and comparison baselines.',
          operations: [
            {
              id: 'view_tests',
              label: 'View scenarios, tests, metrics, and archives',
              allowed: true,
              grant_source: 'global',
            },
            {
              id: 'manage_tests',
              label: 'Create, start, stop, pause, move, scale, and delete tests or scenarios',
              allowed: true,
              grant_source: 'project',
            },
          ],
        },
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [
            { id: 'view_system', label: 'View settings and inventory', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Update system settings', allowed: true, grant_source: 'global' },
            { id: 'manage_domains', label: 'Manage domains', allowed: true, grant_source: 'global' },
            { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'global' },
            { id: 'manage_users', label: 'Manage users', allowed: true, grant_source: 'global' },
            { id: 'manage_user_bindings', label: 'Manage user bindings', allowed: true, grant_source: 'global' },
            { id: 'manage_service_accounts', label: 'Manage service accounts', allowed: true, grant_source: 'global' },
            { id: 'view_user_activity', label: 'View user activity', allowed: true, grant_source: 'global' },
            { id: 'view_audit', label: 'View audit', allowed: true, grant_source: 'global' },
          ],
        },
      ],
    })
    apiMock.getHealth.mockResolvedValue({ status: 'healthy', version: '0.1.0', ws_clients: 1, test_count: 0 })
    apiMock.getSystemInventory.mockResolvedValue({
      execution_mode: 'distributed',
      controller: {
        id: 'controller-1',
        status: 'healthy',
        address: ':8080',
        version: '0.1.0',
        execution_mode: 'distributed',
      },
      generators: [
        {
          target: 'apexload-generator-0.apexload-generator:9090',
          generator_id: 'apexload-generator-0',
          status: 'connected',
          available_capacity: 9600,
          active_vusers: 400,
          cpu_percent: 12,
          memory_bytes: 128 * 1024 * 1024,
          goroutine_count: 120,
	          cpu_limit_cores: 4,
	          memory_limit_bytes: 8 * 1024 * 1024 * 1024,
	          max_vusers: 10000,
        },
        {
          target: 'apexload-generator-1.apexload-generator:9090',
          generator_id: 'apexload-generator-1',
          status: 'connected',
          available_capacity: 7500,
          active_vusers: 500,
          cpu_percent: 15,
          memory_bytes: 140 * 1024 * 1024,
          goroutine_count: 122,
	          cpu_limit_cores: 2,
	          memory_limit_bytes: 4 * 1024 * 1024 * 1024,
	          max_vusers: 8000,
        },
      ],
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [] })
    apiMock.getDataPool.mockResolvedValue({ rows: [] })
    apiMock.listTests.mockResolvedValue({ tests: [] })
    apiMock.getUsageAccounting.mockResolvedValue({
      generated_at: '2026-05-18T12:00:00Z',
      project_id: 'project-1',
      totals: {
        run_count: 2,
        total_vusers: 15,
        duration_seconds: 5400,
        vuser_seconds: 81000,
        archive_bytes: 2097152,
        status_counts: { COMPLETE: 2 },
      },
      by_protocol: [
        { key: 'http', run_count: 2, group_count: 2, total_vusers: 15, duration_seconds: 5400, vuser_seconds: 81000, status_counts: { COMPLETE: 2 } },
      ],
      by_region: [
        { key: 'us-east', run_count: 2, total_vusers: 15, duration_seconds: 5400, vuser_seconds: 81000, status_counts: { COMPLETE: 2 } },
      ],
    })
    apiMock.listUsageAccountingSnapshots.mockResolvedValue({
      snapshots: [
        {
          id: 'usage-snapshot-1',
          project_id: 'project-1',
          generated_at: '2026-05-18T12:00:00Z',
          created_at: '2026-05-18T12:01:00Z',
          usage: {
            generated_at: '2026-05-18T12:00:00Z',
            project_id: 'project-1',
            totals: {
              run_count: 2,
              total_vusers: 15,
              duration_seconds: 5400,
              vuser_seconds: 81000,
              archive_bytes: 2097152,
              status_counts: { COMPLETE: 2 },
            },
          },
        },
      ],
      count: 1,
      limit: 5,
      offset: 0,
    })
    apiMock.captureUsageAccountingSnapshot.mockResolvedValue({
      id: 'usage-snapshot-2',
      project_id: 'project-1',
      generated_at: '2026-05-18T13:00:00Z',
      created_at: '2026-05-18T13:01:00Z',
      usage: {
        generated_at: '2026-05-18T13:00:00Z',
        project_id: 'project-1',
        totals: {
          run_count: 3,
          total_vusers: 25,
          duration_seconds: 7200,
          vuser_seconds: 120000,
          archive_bytes: 3145728,
          status_counts: { COMPLETE: 3 },
        },
      },
    })
    apiMock.downloadUsageAccounting.mockResolvedValue(new Blob(['usage csv'], { type: 'text/csv' }))
    apiMock.planArchiveRetention.mockResolvedValue({
      generated_at: '2026-05-18T12:00:00Z',
      dry_run: true,
      candidates: [
        {
          test_id: 'run-expired',
          project_id: 'project-1',
          release_id: 'rel-1',
          run_status: 'COMPLETE',
          archive_path: '/tmp/run-expired',
          policy_name: 'default',
          artifact_type: 'bundle',
          compliance_class: 'standard',
          reason: 'expired_by_policy',
          retention_days: 45,
          completed_at: '2026-03-01T12:00:00Z',
          expired_at: '2026-04-15T12:00:00Z',
        },
      ],
      summary: { candidate_count: 1, pruned_count: 0, failed_count: 0 },
    })
    apiMock.applyArchiveRetention.mockResolvedValue({
      generated_at: '2026-05-18T12:01:00Z',
      dry_run: false,
      candidates: [
        {
          test_id: 'run-expired',
          project_id: 'project-1',
          release_id: 'rel-1',
          run_status: 'COMPLETE',
          archive_path: '/tmp/run-expired',
          policy_name: 'default',
          artifact_type: 'bundle',
          compliance_class: 'standard',
          reason: 'expired_by_policy',
          retention_days: 45,
          completed_at: '2026-03-01T12:00:00Z',
          expired_at: '2026-04-15T12:00:00Z',
        },
      ],
      results: [{ test_id: 'run-expired', archive_path: '/tmp/run-expired', status: 'pruned', compliance_class: 'standard', reason: 'expired_by_policy' }],
      summary: { candidate_count: 1, pruned_count: 1, failed_count: 0 },
    })
    applicationApiMock.listApplications.mockResolvedValue({ applications: [] })
    applicationApiMock.listReleases.mockResolvedValue({ releases: [] })
    applicationApiMock.createRelease.mockReset()
    repositoryApiMock.listDomains.mockResolvedValue({ domains: [defaultDomain], count: 1 })
    repositoryApiMock.createDomain.mockResolvedValue({ domain: retailDomain, application_repository: { id: 'repo-retail', domain_id: retailDomain.id, name: 'Application Repository', created_at: '', updated_at: '' }, default_category: { id: 'category-retail', domain_id: retailDomain.id, repository_id: 'repo-retail', name: 'Uncategorized', created_at: '', updated_at: '' } })
    repositoryApiMock.updateDomain.mockResolvedValue(retailDomain)
    repositoryApiMock.deleteDomain.mockResolvedValue({ deleted: retailDomain.id })
    repositoryApiMock.getDomainFeatures.mockResolvedValue({
      domain_id: 'default',
      revision: 'feat-rev-1',
      disabled_feature_ids: [],
      categories: [{ id: 'authoring', name: 'Authoring' }],
      features: [
        { id: 'openapi', name: 'OpenAPI import', category: 'authoring', description: 'Import OpenAPI specs' },
      ],
    })
    seedProjectCatalog([
        {
          id: 'project-1',
          name: 'Customer Portal',
          settings: {
            max_concurrent_tests: 2,
            max_vusers: 250,
            redaction_rules: [
              {
                name: 'customer id',
                pattern: 'customer-[0-9]+',
              },
            ],
          },
          created_at: '2026-05-15T00:00:00Z',
          updated_at: '2026-05-15T00:00:00Z',
        },
      ])
    apiMock.listProjectSecrets.mockImplementation(async (projectId: string) => ({
      project_id: projectId,
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [],
      count: 0,
    }))
    apiMock.createProjectSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 1 })
    apiMock.getProjectSecretUsage.mockImplementation(async (projectId: string, name: string) => ({
      project_id: projectId, name, usage_revision: 'usage-1', consumer_count: 0,
      reference_count: 0, consumers: [], limit: 50, offset: 0, has_more: false,
    }))
    apiMock.listApplicationSecrets.mockResolvedValue({
      project_id: 'project-1', application_id: 'app-a',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: [], count: 0,
    })
    apiMock.getApplicationSecretStatuses.mockResolvedValue({ project_id: 'project-1', application_id: 'app-a', secrets: [] })
    apiMock.getApplicationSecretUsage.mockResolvedValue({
      project_id: 'project-1', application_id: 'app-a', name: '', usage_revision: 'usage-1', consumer_count: 0,
      reference_count: 0, consumers: [], limit: 50, offset: 0, has_more: false,
    })
    apiMock.rotateProjectSecret.mockResolvedValue({
      project_id: 'project-1',
      secret: { name: 'LOGIN_TOKEN', provider: 'encrypted_database', writable: true },
    })
  })

  afterEach(async () => {
    try {
      await act(async () => {
        root.unmount()
      })
    } finally {
      container.remove()
      // Reset, not just clear: mockClear keeps queued mock*Once responses and
      // per-test implementations, so a test that fails or times out before
      // consuming them would hand them to the next test. beforeEach reinstalls
      // the defaults.
      vi.resetAllMocks()
      window.sessionStorage.clear()
      clearSettingsLocalStorage()
      if (window.location.hash) window.location.hash = ''
      delete (window as BridgeWindow).go
    }
  })

  it('keeps a feature destination visible while permissions load and after denial', async () => {
    let resolve!: (value: unknown) => void
    apiMock.getAuthEffectiveAccess.mockReturnValue(new Promise(done => { resolve = done }))
    await act(async () => root.render(<SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="features" />))
    expect(container.querySelector<HTMLElement>('#settings-section-feature-access')?.hidden).toBe(false)
    expect(container.querySelector<HTMLElement>('#settings-section-general')?.hidden).toBe(true)
    expect(container.textContent).toContain('Loading feature policy permissions')
    expect(container.querySelector('nav[aria-label="Access administration"] a[aria-current="page"]')?.querySelector('span')?.textContent).toBe('Domain feature policy')
    await act(async () => resolve({enabled:true,authenticated:true,resources:[]}))
    await flushPromises()
    expect(container.querySelector<HTMLElement>('#settings-section-feature-access')?.hidden).toBe(false)
    expect(container.textContent).toContain('You do not have permission to manage domain feature policy.')
    expect(container.querySelector<HTMLElement>('#settings-task-navigation')?.hidden).toBe(true)
  })

  it('opens the database browser for system admins and hides it from everyone else', async () => {
    const navEntries = () => [...container.querySelectorAll('#settings-task-navigation button')].map(item => item.textContent?.trim())
    await act(async () => root.render(<SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="database" resourceId="tests" />))
    await flushPromises()
    expect(container.querySelector('[data-testid="database-browser"]')?.textContent).toBe('browser canManage=true table=tests')
    expect(navEntries()).toContain('Database browser')
    expect(container.textContent).not.toContain('Return to Fleet monitoring')
    expect(container.textContent).toContain('Read only (system admin)')
    act(() => root.unmount())

    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true, authenticated: true, project_id: 'project-1',
      resources: [{ id: 'system_configuration', name: 'System Configuration', description: '', operations: [
        { id: 'view_system', label: 'View settings and inventory', allowed: true, grant_source: 'global' },
        { id: 'manage_system', label: 'Update system settings', allowed: false },
      ] }],
    })
    root = createRoot(container)
    await act(async () => root.render(<SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="database" />))
    await flushPromises()
    expect(container.querySelector('[data-testid="database-browser"]')?.textContent).toContain('canManage=false')
    expect(navEntries()).not.toContain('Database browser')
    const search = container.querySelector('#settings-task-navigation input[type="search"]') as HTMLInputElement
    await setFieldValue(search, 'database')
    expect(navEntries()).not.toContain('Database browser')
  })

  it('opens the Controllers view for system admins and hides it from everyone else', async () => {
    apiMock.getControllerInstances.mockResolvedValue({
      generated_at: '2026-12-03T18:00:00Z',
      controllers: [{
        id: 'ctrl-1',
        internal_addr: '127.0.0.1:8080',
        build_version: 'dev',
        build_commit: 'abc1234',
        execution_slot: 0,
        state: 'accepting',
        wrapping_key_status: 'healthy',
        load_score: 0.1,
        started_at: '2026-12-03T17:00:00Z',
        heartbeat_at: '2026-12-03T18:00:00Z',
        expires_at: '2026-12-03T18:00:20Z',
      }],
    })
    const navEntries = () => [...container.querySelectorAll('#settings-task-navigation button')].map(item => item.textContent?.trim())
    // SettingsPage lazy-loads ControllersPage. Load the module first so the
    // microtask flushes below don't race its transform on a busy machine.
    await import('./ControllersPage')
    await act(async () => root.render(<SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="controllers" />))
    for (let attempt = 0; attempt < 20 && !container.textContent?.includes('ctrl-1'); attempt++) {
      await flushPromises()
    }
    expect(container.textContent).toContain('ctrl-1')
    expect(navEntries()).toContain('Controllers')
    expect(container.textContent).not.toContain('Return to Fleet monitoring')
    expect(container.textContent).toContain('Editable (system admin)')
    act(() => root.unmount())

    apiMock.getControllerInstances.mockClear()
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true, authenticated: true, project_id: 'project-1',
      resources: [{ id: 'system_configuration', name: 'System Configuration', description: '', operations: [
        { id: 'view_system', label: 'View settings and inventory', allowed: true, grant_source: 'global' },
        { id: 'manage_system', label: 'Update system settings', allowed: false },
      ] }],
    })
    root = createRoot(container)
    await act(async () => root.render(<SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="controllers" />))
    await flushPromises()
    expect(apiMock.getControllerInstances).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Only system administrators can view live controller instances.')
    expect(navEntries()).not.toContain('Controllers')
    const search = container.querySelector('#settings-task-navigation input[type="search"]') as HTMLInputElement
    await setFieldValue(search, 'controller')
    expect(navEntries()).not.toContain('Controllers')
  })

  it('edits and deletes a project from the catalog with confirmation', async () => {
    projectContextMock.deleteProject.mockResolvedValue({ deleted: 'project-1' })
    projectApiMock.updateProject.mockResolvedValue({ id: 'project-1', name: 'Checkout renamed', created_at: '', updated_at: '' })
    await act(async () => root.render(<SettingsPage theme="dark" onThemeChange={vi.fn()} />))
    await flushPromises()
    await selectTopLevelSettingsTab('Projects')
    const editor = container.querySelector('[aria-label="Edit selected project"]')!
    expect(editor).not.toBeNull()
    const input = editor.querySelector('input')!
    await setFieldValue(input, 'Checkout renamed')
    await act(async () => (Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Save') as HTMLButtonElement).click())
    expect(projectApiMock.updateProject).toHaveBeenCalledWith('project-1', expect.objectContaining({ name: 'Checkout renamed' }))
    await act(async () => (Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Delete') as HTMLButtonElement).click())
    expect(projectContextMock.deleteProject).not.toHaveBeenCalled()
    const dialog = document.body.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('Checkout renamed')
    await act(async () => (Array.from(dialog.querySelectorAll('button')).find(button => button.textContent === 'Delete Project') as HTMLButtonElement).click())
    expect(projectContextMock.deleteProject).toHaveBeenCalledWith('project-1')
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
  })

  it('keeps an Entra project draft through revalidation of the same catalog row', async () => {
    const authStatus = { enabled: true, authenticated: true, mode: 'oidc', provider: 'entra' } as const
    const render = (pending: boolean, authorityKey = 'original grants') => root.render(
      <SettingsPage theme="dark" onThemeChange={vi.fn()} authStatus={authStatus} authorityRefreshPending={pending} authorityKey={authorityKey} />,
    )
    await act(async () => render(false))
    await flushPromises()
    await selectTopLevelSettingsTab('Projects')
    const draft = container.querySelector<HTMLInputElement>('input[aria-label="Edit project name"]')!
    expect(draft).not.toBeNull()
    await setFieldValue(draft, 'Unsaved Entra project name')

    apiMock.getAuthEffectiveAccess.mockRejectedValueOnce(new Error('Permissions temporarily unavailable'))
    await act(async () => render(true, 'updated grants'))
    expect(container.querySelector('.settings-page')?.hasAttribute('inert')).toBe(true)
    seedProjectCatalog(projectContextMock.projects.map(project => ({ ...project })))
    await act(async () => render(false, 'updated grants'))
    expect(container.querySelector('.settings-page')?.hasAttribute('inert')).toBe(true)
    const retry = findButton('Retry access check')!
    expect(retry).not.toBeNull()
    await act(async () => retry.click())
    await flushPromises()
    expect(findButton('Retry access check')).toBeFalsy()
    expect(container.querySelector('.settings-page')?.hasAttribute('inert')).toBe(false)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Edit project name"]')?.value).toBe('Unsaved Entra project name')
  })

  it('closes an open mutation confirmation when Entra authority is rechecked', async () => {
    const authStatus = { enabled: true, authenticated: true, mode: 'oidc', provider: 'entra' } as const
    const render = (pending: boolean) => root.render(
      <SettingsPage theme="dark" onThemeChange={vi.fn()} authStatus={authStatus} authorityRefreshPending={pending} />,
    )
    await act(async () => render(false))
    await flushPromises()
    await selectTopLevelSettingsTab('Projects')
    const editor = container.querySelector('[aria-label="Edit selected project"]')!
    const remove = Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Delete')!
    await act(async () => remove.click())
    expect(document.body.querySelector('[role="dialog"]')).not.toBeNull()

    await act(async () => render(true))
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    await act(async () => render(false))
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(projectContextMock.deleteProject).not.toHaveBeenCalled()
  })

  it('drops a queued project deletion after an Entra authority transition', async () => {
    const render = (pending: boolean) => root.render(
      <NavigationGuardProvider>
        <SettingsPage theme="dark" onThemeChange={vi.fn()} authorityRefreshPending={pending} />
      </NavigationGuardProvider>,
    )
    await act(async () => render(false))
    await flushPromises()
    await selectTopLevelSettingsTab('Projects')
    const editor = container.querySelector('[aria-label="Edit selected project"]')!
    const name = editor.querySelector<HTMLInputElement>('input[aria-label="Edit project name"]')!
    await setFieldValue(name, 'Unsaved project name')
    const remove = Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Delete')!
    await act(async () => remove.click())
    const prompt = document.querySelector('.unsaved-changes-modal')
    expect(prompt).not.toBeNull()

    await act(async () => render(true))
    await act(async () => render(false))
    const discard = Array.from(prompt?.querySelectorAll('button') || []).find(button => button.textContent === 'Discard changes')!
    await act(async () => discard.click())
    expect(document.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(projectContextMock.deleteProject).not.toHaveBeenCalled()
  })

  it('locks duplicate project deletion requests and unlocks retry after failure', async () => {
    let rejectDelete!: (error: Error) => void
    projectContextMock.deleteProject.mockImplementationOnce(() => new Promise((_, reject) => { rejectDelete = reject }))
    await act(async () => root.render(<SettingsPage theme="dark" onThemeChange={vi.fn()} />))
    await flushPromises()
    await selectTopLevelSettingsTab('Projects')
    const editor = container.querySelector('[aria-label="Edit selected project"]')!
    await act(async () => (Array.from(editor.querySelectorAll('button')).find(button => button.textContent === 'Delete') as HTMLButtonElement).click())
    const dialog = document.body.querySelector('[role="dialog"]')!
    const confirm = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent === 'Delete Project') as HTMLButtonElement
    await act(async () => { confirm.click(); confirm.click() })
    expect(projectContextMock.deleteProject).toHaveBeenCalledTimes(1)
    expect(confirm.disabled).toBe(true)
    await act(async () => rejectDelete(new Error('Project has active runs')))
    expect(dialog.textContent).toContain('Project has active runs')
    expect(confirm.disabled).toBe(false)
    expect(document.body.textContent).not.toContain('Deleted project Checkout')
    projectContextMock.deleteProject.mockResolvedValueOnce({ deleted: 'project-1' })
    await act(async () => confirm.click())
    expect(projectContextMock.deleteProject).toHaveBeenCalledTimes(2)
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
  })

  it('defaults General to the Platform panel and switches panels accessibly', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    const topbar = container.querySelector('[data-testid="settings-topbar"]')
    expect(topbar?.textContent).not.toContain('Performance thresholds')
    expect(container.querySelector('nav[aria-label="Settings sections"]')?.textContent).toContain('Alert & stop policies')
    expect(container.querySelector('.settings-section-switcher')).toBeNull()

    const platformButton = findGeneralSubnavButton(generalSection, 'Platform')
    const usageButton = findGeneralSubnavButton(generalSection, 'Usage')
    const platformPanel = generalSection.querySelector('#settings-general-panel-platform')
    const usagePanel = generalSection.querySelector('#settings-general-panel-usage')

    expect(platformButton?.getAttribute('aria-selected')).toBe('true')
    expect(platformPanel?.hasAttribute('hidden')).toBe(false)
    expect(usagePanel?.hasAttribute('hidden')).toBe(true)

    expect(usageButton).toBeTruthy()
    if (!usageButton) return
    await act(async () => {
      usageButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(usageButton.getAttribute('aria-selected')).toBe('true')
    expect(platformPanel?.hasAttribute('hidden')).toBe(true)
    expect(usagePanel?.hasAttribute('hidden')).toBe(false)
  })

  it('keeps edited platform settings while switching General panels', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    const maxConcurrentInput = findSettingInput(generalSection, 'Max Concurrent Tests')
    expect(maxConcurrentInput).toBeTruthy()
    if (!maxConcurrentInput) return

    await setFieldValue(maxConcurrentInput, '12')

    const usageButton = findGeneralSubnavButton(generalSection, 'Usage')
    const platformButton = findGeneralSubnavButton(generalSection, 'Platform')
    expect(usageButton).toBeTruthy()
    expect(platformButton).toBeTruthy()
    if (!usageButton || !platformButton) return

    await act(async () => {
      usageButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      platformButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(findSettingInput(generalSection, 'Max Concurrent Tests')?.value).toBe('12')
    expect(findButton('Save pending settings')?.disabled).toBe(false)
  })

  it('edits administrator-owned schedule governance and calendar defaults from Settings', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Governance')

    const governancePanel = generalSection.querySelector('#settings-general-panel-governance')
    expect(governancePanel).toBeTruthy()
    const governanceTabs = Array.from(governancePanel?.querySelectorAll(':scope > .settings-subsection-layout > .settings-subnav .settings-subnav-label') || [])
      .map(tab => tab.textContent)
    expect(governanceTabs).toEqual(['Schedule defaults', 'Script imports', 'Service account APIs', 'Governance audit'])
    expect(findSettingsSubnavButton(governancePanel || generalSection, 'Schedule defaults')?.getAttribute('aria-selected')).toBe('true')
    expect(governancePanel?.querySelector('#settings-governance-panel-schedule-defaults')?.hasAttribute('hidden')).toBe(false)
    expect(governancePanel?.querySelector('#settings-governance-panel-service-account-apis')?.hasAttribute('hidden')).toBe(true)
    expect(governancePanel?.querySelector('#settings-governance-panel-recent-audit-events')?.hasAttribute('hidden')).toBe(true)

    expect(generalSection.textContent).toContain('Schedule defaults')
    const approvalSelect = findSettingSelect(generalSection, 'Approval Policy')
    const missedRunSelect = findSettingSelect(generalSection, 'Missed Run Policy')
    expect(approvalSelect?.value).toBe('auto')
    expect(missedRunSelect?.value).toBe('skip')
    expect(missedRunSelect).toBeTruthy()
    expect(approvalSelect).toBeTruthy()
    if (!approvalSelect || !missedRunSelect) return

    await setFieldValue(approvalSelect, 'production')
    await setFieldValue(missedRunSelect, 'catch_up_once')

    const blackoutRow = Array.from(generalSection.querySelectorAll('.setting-row')).find(row => row.textContent?.includes('Blackout Window'))
    const availabilityRow = Array.from(generalSection.querySelectorAll('.setting-row')).find(row => row.textContent?.includes('Availability Window'))
    const blackoutInputs = Array.from(blackoutRow?.querySelectorAll('input') || []) as HTMLInputElement[]
    const availabilityInputs = Array.from(availabilityRow?.querySelectorAll('input') || []) as HTMLInputElement[]
    expect(blackoutInputs).toHaveLength(2)
    expect(availabilityInputs).toHaveLength(2)

    await setFieldValue(blackoutInputs[0], '00:00')
    await setFieldValue(blackoutInputs[1], '06:00')
    await setFieldValue(availabilityInputs[0], '09:00')
    await setFieldValue(availabilityInputs[1], '17:00')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      schedule_defaults: expect.objectContaining({
        approval_policy: 'production',
        missed_run_policy: 'catch_up_once',
        blackout_start_time: '00:00',
        blackout_end_time: '06:00',
        availability_start_time: '09:00',
        availability_end_time: '17:00',
      }),
    }))
  })

  it('keeps source credential migration default-off and saves an explicit system-admin opt-in', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    await selectGeneralSubnav(generalSection, 'Governance')
    await selectSettingsSubnav(generalSection, 'Script imports')

    const policyInput = findSettingInput(generalSection, 'Allow source secret migration')
    expect(policyInput?.checked).toBe(false)
    expect(policyInput?.disabled).toBe(false)
    await act(async () => policyInput?.click())

    const saveButton = findButton('Save pending settings')
    expect(saveButton?.disabled).toBe(false)
    await act(async () => saveButton?.click())
    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      script_imports: { allow_source_secret_migration: true, allow_retained_credential_transport_edits: false },
    }))
  })

  it('does not render an obsolete proxy/TLS edit gate under script imports governance', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    await selectGeneralSubnav(generalSection, 'Governance')
    await selectSettingsSubnav(generalSection, 'Script imports')

    expect(findSettingInput(generalSection, 'Allow source secret migration')).toBeTruthy()
    expect(findSettingInput(generalSection, 'Allow proxy and TLS edits on imported scripts')).toBeUndefined()
  })

  it('subdivides capacity, project, and integration settings into focused panels', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    expect(findSettingsSubnavButton(capacitySection, 'Availability')?.getAttribute('aria-selected')).toBe('true')
    expect(capacitySection.querySelector('#settings-capacity-panel-availability')?.hasAttribute('hidden')).toBe(false)
    await selectSettingsSubnav(capacitySection, 'Generator profile')
    expect(capacitySection.querySelector('#settings-capacity-panel-availability')?.hasAttribute('hidden')).toBe(true)
    expect(capacitySection.querySelector('#settings-capacity-panel-generator')?.hasAttribute('hidden')).toBe(false)

    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return
    expect(findSettingsSubnavButton(projectSection, 'Project catalog')?.getAttribute('aria-selected')).toBe('true')
    await selectSettingsSubnav(projectSection, 'Redaction rules')
    expect(projectSection.querySelector('#settings-projects-panel-catalog')?.hasAttribute('hidden')).toBe(true)
    expect(projectSection.querySelector('#settings-projects-panel-redaction')?.hasAttribute('hidden')).toBe(false)

    await selectTopLevelSettingsTab('Integrations')
    const integrationsSection = container.querySelector('#settings-section-integrations')
    expect(integrationsSection).toBeTruthy()
    if (!integrationsSection) return
    expect(findSettingsSubnavButton(integrationsSection, 'Library federation')?.getAttribute('aria-selected')).toBe('true')
    await selectSettingsSubnav(integrationsSection, 'Notifications')
    expect(integrationsSection.querySelector('#settings-integrations-panel-library')?.hasAttribute('hidden')).toBe(true)
    expect(integrationsSection.querySelector('#settings-integrations-panel-notifications')?.hasAttribute('hidden')).toBe(false)
    await selectSettingsSubnav(integrationsSection, 'APEX platform graphs')
    expect(integrationsSection.querySelector('#settings-integrations-panel-prometheus')?.hasAttribute('hidden')).toBe(false)
  })

  it('edits Prometheus integration settings', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    await selectTopLevelSettingsTab('Integrations')
    const integrationsSection = container.querySelector('#settings-section-integrations')
    expect(integrationsSection).toBeTruthy()
    if (!integrationsSection) return

    await selectSettingsSubnav(integrationsSection, 'APEX platform graphs')
    expect(integrationsSection.textContent).toContain('APEX platform graphs')

    const enabledInput = findSettingInput(integrationsSection, 'Enable APEX platform graphs')
    const urlInput = findSettingInput(integrationsSection, 'Server URL')
    const timeoutInput = findSettingInput(integrationsSection, 'Timeout (seconds)')
    expect(enabledInput).toBeTruthy()
    expect(urlInput).toBeTruthy()
    expect(timeoutInput).toBeTruthy()
    if (!enabledInput || !urlInput || !timeoutInput) return

    await act(async () => {
      enabledInput.click()
    })
    await setFieldValue(urlInput, 'http://prometheus:9090')
    await setFieldValue(timeoutInput, '12')

    await act(async () => {
      findButton('Save pending settings')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalled()
    const calls = apiMock.updateSystemSettings.mock.calls
    const submitted = calls[calls.length - 1]?.[0]
    expect(submitted.prometheus).toEqual({
      enabled: true,
      base_url: 'http://prometheus:9090',
      bearer_token_env_var: '',
      allow_label_values: false,
      timeout_seconds: 12,
    })
  })

  it('creates a domain from the top-level Domains settings section and selects it', async () => {
    const paymentsDomain: Domain = {
      id: 'domain-payments',
      name: 'Payments',
      description: 'Payment systems',
      created_at: '2026-05-03T00:00:00Z',
      updated_at: '2026-05-03T00:00:00Z',
    }
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: domainAccessResources(true),
    })
    repositoryApiMock.createDomain.mockResolvedValue({
      domain: paymentsDomain,
      application_repository: { id: 'repo-payments', domain_id: paymentsDomain.id, name: 'Application Repository', created_at: '', updated_at: '' },
      default_category: { id: 'category-payments', domain_id: paymentsDomain.id, repository_id: 'repo-payments', name: 'Uncategorized', created_at: '', updated_at: '' },
    })
    repositoryApiMock.listDomains.mockResolvedValue({ domains: [defaultDomain, paymentsDomain], count: 2 })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPageDomainHarness initialDomains={[defaultDomain]} />)
    })
    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    expect(domainSection).toBeTruthy()
    if (!domainSection) return

    const createRow = domainSection.querySelector('.inline-create-row')
    const inputs = Array.from(createRow?.querySelectorAll('input') || []) as HTMLInputElement[]
    expect(inputs).toHaveLength(2)
    if (inputs.length !== 2) return
    await setFieldValue(inputs[0], 'Payments')
    await setFieldValue(inputs[1], 'Payment systems')

    const addButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Add domain') as HTMLButtonElement | undefined
    expect(addButton?.disabled).toBe(false)
    expect(addButton).toBeTruthy()
    if (!addButton) return
    await act(async () => {
      addButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(repositoryApiMock.createDomain).toHaveBeenCalledWith({ name: 'Payments', description: 'Payment systems' })
    expect(repositoryApiMock.listDomains).toHaveBeenCalled()
    expect(container.textContent).toContain('Domain "Payments" created.')
    expect(domainSection.querySelector('.settings-app-card.active')?.textContent).toContain('Payments')
  })

  it('does not repeat a committed domain create when catalog reconciliation fails', async () => {
    const paymentsDomain: Domain = {
      id: 'domain-payments',
      name: 'Payments',
      description: 'Payment systems',
      created_at: '2026-05-03T00:00:00Z',
      updated_at: '2026-05-03T00:00:00Z',
    }
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: domainAccessResources(true),
    })
    repositoryApiMock.createDomain.mockResolvedValue({
      domain: paymentsDomain,
      application_repository: { id: 'repo-payments', domain_id: paymentsDomain.id, name: 'Application Repository', created_at: '', updated_at: '' },
      default_category: { id: 'category-payments', domain_id: paymentsDomain.id, repository_id: 'repo-payments', name: 'Uncategorized', created_at: '', updated_at: '' },
    })
    repositoryApiMock.listDomains
      .mockRejectedValueOnce(new Error('catalog unavailable'))
      .mockResolvedValueOnce({ domains: [defaultDomain, paymentsDomain], count: 2 })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPageDomainHarness initialDomains={[defaultDomain]} />)
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Domains')

    const domainSection = container.querySelector('#settings-section-domains')
    expect(domainSection).toBeTruthy()
    if (!domainSection) return
    const inputs = Array.from(domainSection.querySelector('.inline-create-row')?.querySelectorAll('input') || []) as HTMLInputElement[]
    await setFieldValue(inputs[0], 'Payments')
    await setFieldValue(inputs[1], 'Payment systems')
    const addButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Add domain') as HTMLButtonElement

    await act(async () => {
      addButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(repositoryApiMock.createDomain).toHaveBeenCalledTimes(1)
    expect(domainSection.textContent).toContain('The create succeeded—do not create it again.')
    const retryButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Retry') as HTMLButtonElement
    await act(async () => {
      retryButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(repositoryApiMock.createDomain).toHaveBeenCalledTimes(1)
    expect(repositoryApiMock.listDomains).toHaveBeenCalledTimes(2)
    expect(domainSection.textContent).not.toContain('The create succeeded—do not create it again.')
  })

  it('renames and describes the selected domain from Settings', async () => {
    const updatedDomain: Domain = {
      ...retailDomain,
      name: 'Retail Banking',
      description: 'Digital banking journeys',
      updated_at: '2026-05-04T00:00:00Z',
    }
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: domainAccessResources(true),
    })
    let finishSave!: (domain: Domain) => void
    repositoryApiMock.updateDomain.mockImplementation(() => new Promise<Domain>(resolve => { finishSave = resolve }))
    repositoryApiMock.listDomains.mockResolvedValue({ domains: [defaultDomain, updatedDomain], count: 2 })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPageDomainHarness />)
    })
    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    expect(domainSection).toBeTruthy()
    if (!domainSection) return

    const retailButton = Array.from(domainSection.querySelectorAll('.settings-app-card')).find(button => button.textContent?.includes('Retail')) as HTMLButtonElement | undefined
    expect(retailButton).toBeTruthy()
    if (!retailButton) return
    await act(async () => {
      retailButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const selectedRow = Array.from(domainSection.querySelectorAll('.setting-row')).find(row => row.textContent?.includes('Selected Domain'))
    const nameInput = selectedRow?.querySelector('input') as HTMLInputElement | null
    const descriptionInput = selectedRow?.querySelector('textarea') as HTMLTextAreaElement | null
    expect(nameInput).toBeTruthy()
    expect(descriptionInput).toBeTruthy()
    if (!nameInput || !descriptionInput) return
    await setFieldValue(nameInput, 'Retail Banking')
    await setFieldValue(descriptionInput, 'Digital banking journeys')

    const saveButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Save') as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(nameInput.matches(':disabled')).toBe(true)
    expect(descriptionInput.matches(':disabled')).toBe(true)
    expect(findButton('Cancel domain changes')?.disabled).toBe(true)
    expect(findButton('Save domain changes')?.disabled).toBe(true)
    await act(async () => finishSave(updatedDomain))
    await flushPromises()

    expect(repositoryApiMock.updateDomain).toHaveBeenCalledWith(retailDomain.id, {
      name: 'Retail Banking',
      description: 'Digital banking journeys',
    })
    expect(container.textContent).toContain('Domain "Retail Banking" saved.')
    expect(domainSection.querySelector('.settings-app-card.active')?.textContent).toContain('Retail Banking')
    expect(JSON.parse(window.sessionStorage.getItem('apexload.settings.domainMessage') || '{}').value).toBe('Domain "Retail Banking" saved.')
  })

  it('guards domain deletion for default and non-empty domains', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: domainAccessResources(true),
    })
    seedProjectCatalog([
        {
          id: 'project-retail',
          domain_id: retailDomain.id,
          name: 'Retail Checkout',
          created_at: '2026-05-15T00:00:00Z',
          updated_at: '2026-05-15T00:00:00Z',
        },
      ])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPageDomainHarness />)
    })
    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    expect(domainSection).toBeTruthy()
    if (!domainSection) return

    let deleteButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Delete') as HTMLButtonElement | undefined
    expect(deleteButton?.disabled).toBe(true)
    expect(domainSection.textContent).toContain('Default domain cannot be deleted.')

    const retailButton = Array.from(domainSection.querySelectorAll('.settings-app-card')).find(button => button.textContent?.includes('Retail')) as HTMLButtonElement | undefined
    expect(retailButton).toBeTruthy()
    if (!retailButton) return
    await act(async () => {
      retailButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    deleteButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Delete') as HTMLButtonElement | undefined
    expect(deleteButton?.disabled).toBe(true)
    expect(domainSection.textContent).toContain('1 project must be moved or deleted first.')
    expect(repositoryApiMock.deleteDomain).not.toHaveBeenCalled()
  })

  it('deletes an empty non-default domain after confirmation and selects a fallback', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: domainAccessResources(true),
    })
    repositoryApiMock.listDomains.mockResolvedValue({ domains: [defaultDomain], count: 1 })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPageDomainHarness />)
    })
    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    expect(domainSection).toBeTruthy()
    if (!domainSection) return

    const retailButton = Array.from(domainSection.querySelectorAll('.settings-app-card')).find(button => button.textContent?.includes('Retail')) as HTMLButtonElement | undefined
    expect(retailButton).toBeTruthy()
    if (!retailButton) return
    await act(async () => {
      retailButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const deleteButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Delete') as HTMLButtonElement | undefined
    expect(deleteButton?.disabled).toBe(false)
    expect(deleteButton).toBeTruthy()
    if (!deleteButton) return
    await act(async () => {
      deleteButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const confirmButton = Array.from(container.querySelectorAll('[role="dialog"] button')).find(button => button.textContent?.trim() === 'Delete Domain') as HTMLButtonElement | undefined
    expect(confirmButton).toBeTruthy()
    if (!confirmButton) return
    await act(async () => {
      confirmButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(repositoryApiMock.deleteDomain).toHaveBeenCalledWith(retailDomain.id)
    expect(container.textContent).toContain('Domain "Retail" deleted.')
    expect(domainSection.querySelector('.settings-app-card.active')?.textContent).toContain('Default Domain')
  })

  it('keeps failed domain deletion reviewable and prevents duplicate pending requests', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({ enabled: true, authenticated: true, resources: domainAccessResources(true) })
    let rejectDelete!: (error: Error) => void
    repositoryApiMock.deleteDomain.mockImplementationOnce(() => new Promise((_, reject) => { rejectDelete = reject }))
    await act(async () => { renderWithSettingsTopbar(root, <SettingsPageDomainHarness />) })
    await flushPromises()
    await selectTopLevelSettingsTab('Domains')
    const section = container.querySelector('#settings-section-domains')!
    const retail = Array.from(section.querySelectorAll<HTMLButtonElement>('.settings-app-card')).find(button => button.textContent?.includes('Retail'))!
    await act(async () => retail.click())
    await act(async () => Array.from(section.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Delete')!.click())
    const confirm = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent === 'Delete Domain')!
    await act(async () => { confirm.click(); confirm.click() })
    expect(repositoryApiMock.deleteDomain).toHaveBeenCalledTimes(1)
    expect(confirm.disabled).toBe(true)
    await act(async () => rejectDelete(new Error('Domain service unavailable')))
    expect(container.querySelector('[role="dialog"] [role="alert"]')?.textContent).toContain('Domain service unavailable')
    expect(confirm.disabled).toBe(false)
    expect(confirm.textContent).toBe('Delete Domain')
  })

  it('disables domain write controls when manage_domains is denied', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: domainAccessResources(false),
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPageDomainHarness />)
    })
    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    expect(domainSection).toBeTruthy()
    if (!domainSection) return

    const createInput = domainSection.querySelector('.inline-create-row input') as HTMLInputElement | null
    expect(createInput).toBeTruthy()
    if (!createInput) return
    await setFieldValue(createInput, 'Restricted')

    const addButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Add domain') as HTMLButtonElement | undefined
    const saveButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Save') as HTMLButtonElement | undefined
    const deleteButton = Array.from(domainSection.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Delete') as HTMLButtonElement | undefined

    expect(addButton?.disabled).toBe(true)
    expect(saveButton?.disabled).toBe(true)
    expect(deleteButton?.disabled).toBe(true)
    expect(domainSection.textContent).toContain('Current session can view domains but cannot change them.')
    expect(repositoryApiMock.createDomain).not.toHaveBeenCalled()
  })

  it('offers Solarized Dark in the dashboard theme selector', async () => {
    const onThemeChange = vi.fn()

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage destinationId="preferences" theme="dark" onThemeChange={onThemeChange} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('[aria-label="Personal preferences"]')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    const themeSelect = generalSection.querySelector('select')
    expect(Array.from(themeSelect?.options || []).map(option => option.value)).toEqual(['system', 'dark', 'light', 'solarized-dark', 'solarized-light', 'monokai-dimmed'])

    expect(themeSelect).toBeTruthy()
    if (!themeSelect) return
    await setFieldValue(themeSelect, 'solarized-dark')

    expect(onThemeChange).toHaveBeenCalledWith('solarized-dark')
  })

  it('opens the requested integrations section from navigation handoff', async () => {
    window.localStorage.setItem('apexload.settings.focusSection', 'integrations')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const integrationsSection = container.querySelector('#settings-section-integrations')
    const generalSection = container.querySelector('#settings-section-general')
    expect(integrationsSection).toBeTruthy()
    expect(generalSection).toBeTruthy()
    expect(integrationsSection?.hasAttribute('hidden')).toBe(false)
    expect(generalSection?.hasAttribute('hidden')).toBe(true)
    expect(window.localStorage.getItem('apexload.settings.focusSection')).toBeNull()
  })

  it('keeps stock capacity settings until the operator explicitly applies live pod capacity', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return

    await selectTopLevelSettingsTab('Capacity planning')
    await selectSettingsSubnav(capacitySection, 'Generator profile')

    const maxVUsersInput = findSettingInput(capacitySection, 'Generator Max VUsers')
    const cpuCoresInput = findSettingInput(capacitySection, 'Generator CPU (cores)')
    const memoryInput = findSettingInput(capacitySection, 'Generator Memory (MB)')

    await selectSettingsSubnav(capacitySection, 'Availability')
    const availableGeneratorsInput = findSettingInput(capacitySection, 'Configured Available Generators')

    expect(cpuCoresInput?.value).toBe('4')
    expect(memoryInput?.value).toBe('8192')
    expect(maxVUsersInput?.value).toBe('10000')
    expect(availableGeneratorsInput?.value).toBe('1')
    expect(container.textContent).toContain('4 CPU / 8192 MB')
    expect(container.querySelector('.settings-overview')).toBeNull()
    expect(container.textContent).not.toContain('Save State')
    expect(container.textContent).not.toContain('Up to date')
    expect(apiMock.getSystemInventory).not.toHaveBeenCalled()
  })

  it('plans archive retention pruning from the capacity settings section', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return

    await selectTopLevelSettingsTab('Capacity planning')
    await selectSettingsSubnav(capacitySection, 'Retention')

    expect(capacitySection.textContent).toContain('Archive & HAR retention')
    expect(capacitySection.textContent).toContain('Default Retention Days')
    expect(findSettingInput(capacitySection, 'Default Retention Days')?.value).toBe('45')
    expect(capacitySection.textContent).toContain('HAR Retention Days')
    expect(findSettingInput(capacitySection, 'HAR Retention Days')?.value).toBe('7')
    expect(capacitySection.textContent).toContain('HAR Artifact Directory')

    const planButton = Array.from(capacitySection.querySelectorAll('button')).find(button => button.textContent?.includes('Plan Retention'))
    expect(planButton).toBeTruthy()
    if (!planButton) return

    await act(async () => {
      planButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.planArchiveRetention).toHaveBeenCalledTimes(1)
    expect(capacitySection.textContent).toContain('Retention plan found 1 prune candidate.')
    expect(capacitySection.textContent).toContain('run-expired')
    expect(capacitySection.textContent).toContain('default / bundle / standard / expired_by_policy')
  })

  it('surfaces usage accounting snapshots and exports chargeback CSV', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Usage')

    expect(generalSection.textContent).toContain('Usage Accounting')
    expect(findSettingInput(generalSection, 'Usage Snapshot Cadence (seconds)')?.value).toBe('3600')
    expect(generalSection.textContent).toContain('81,000')
    expect(generalSection.textContent).toContain('1h 30m')
    expect(generalSection.textContent).toContain('2.00 MB')
    expect(generalSection.textContent).toContain('COMPLETE=2')
    expect(generalSection.textContent).toContain('usage-snapshot-1')
    expect(generalSection.textContent).toMatch(/Customer Portal · May 18, 2026, \d+:01:00 [AP]M [A-Z]/)
    expect(generalSection.textContent).toContain('2 runs · 81,000 VUser seconds')

    const captureButton = Array.from(generalSection.querySelectorAll('button')).find(button => button.textContent?.includes('Capture Snapshot'))
    expect(captureButton).toBeTruthy()
    if (!captureButton) return

    await act(async () => {
      captureButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.captureUsageAccountingSnapshot).toHaveBeenCalledWith('project-1')
    expect(generalSection.textContent).toContain('Usage snapshot captured for 3 runs.')

    const exportButton = Array.from(generalSection.querySelectorAll('button')).find(button => button.textContent?.includes('Export usage CSV'))
    expect(exportButton).toBeTruthy()
    if (!exportButton) return

    downloadBlobMock.mockResolvedValueOnce('cancelled')
    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.downloadUsageAccounting).toHaveBeenCalledWith('project-1')
    expect(downloadBlobMock).toHaveBeenCalledWith(expect.any(Blob), expect.stringMatching(/^apexload-usage-accounting-\d{4}-\d{2}-\d{2}\.csv$/))
    expect(generalSection.textContent).not.toContain('Usage accounting export downloaded.')

    downloadBlobMock.mockResolvedValueOnce('saved')
    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(generalSection.textContent).toContain('Usage accounting export downloaded.')
  })

  it('publishes a committed usage snapshot and retries only reconciliation', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    await selectGeneralSubnav(generalSection, 'Usage')
    apiMock.listUsageAccountingSnapshots.mockRejectedValueOnce(new Error('snapshot list unavailable'))

    const capture = Array.from(generalSection.querySelectorAll('button'))
      .find(button => button.textContent?.includes('Capture Snapshot')) as HTMLButtonElement | undefined
    await act(async () => capture?.click())
    await flushPromises()

    expect(apiMock.captureUsageAccountingSnapshot).toHaveBeenCalledTimes(1)
    expect(generalSection.textContent).toContain('usage-snapshot-2')
    expect(generalSection.textContent).toContain('The capture succeeded—do not capture again.')

    const refresh = Array.from(generalSection.querySelectorAll('button'))
      .find(button => button.textContent?.includes('Refresh Usage')) as HTMLButtonElement | undefined
    await act(async () => refresh?.click())
    await flushPromises()

    expect(apiMock.captureUsageAccountingSnapshot).toHaveBeenCalledTimes(1)
    expect(apiMock.listUsageAccountingSnapshots).toHaveBeenCalledTimes(3)
  })

  it('edits telemetry SLA budgets in performance thresholds', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const thresholdSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdSection).toBeTruthy()
    if (!thresholdSection) return

    const sampleAgeInput = findSettingInput(thresholdSection, 'Max Telemetry Sample Age (ms)')
    const generatorInput = findSettingInput(thresholdSection, 'Max Generator Lag (ms)')
    const transportInput = findSettingInput(thresholdSection, 'Max Transport Lag (ms)')
    const fanoutInput = findSettingInput(thresholdSection, 'Max Controller Fan-out (ms)')
    const browserInput = findSettingInput(thresholdSection, 'Max Browser Render Lag (ms)')
    expect(sampleAgeInput?.value).toBe('2000')
    expect(generatorInput?.value).toBe('500')
    expect(transportInput?.value).toBe('500')
    expect(fanoutInput?.value).toBe('500')
    expect(browserInput?.value).toBe('500')
    expect(browserInput).toBeTruthy()
    expect(fanoutInput).toBeTruthy()
    expect(sampleAgeInput).toBeTruthy()
    if (!sampleAgeInput || !fanoutInput || !browserInput) return

    await setFieldValue(sampleAgeInput, '1750')
    await setFieldValue(fanoutInput, '275')
    await setFieldValue(browserInput, '325')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      thresholds: expect.objectContaining({
        max_telemetry_sample_age_ms: 1750,
        max_telemetry_generator_lag_ms: 500,
        max_telemetry_transport_lag_ms: 500,
        max_telemetry_controller_fanout_ms: 275,
        max_telemetry_browser_render_lag_ms: 325,
      }),
    }))
  })

  it('adds a reserved capacity pool and saves it in the capacity settings', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return

    // Reserving 4 generators requires the configured inventory to cover them;
    // the form now mirrors the backend overbooking rule before save.
    await selectSettingsSubnav(capacitySection, 'Availability')
    const configuredGeneratorsInput = findSettingInput(capacitySection, 'Configured Available Generators')
    expect(configuredGeneratorsInput).toBeTruthy()
    if (!configuredGeneratorsInput) return
    await setFieldValue(configuredGeneratorsInput, '6')

    await selectSettingsSubnav(capacitySection, 'Standing allocations')

    const reservationSection = container.querySelector('[data-testid="capacity-reservations"]')
    expect(reservationSection).toBeTruthy()
    if (!reservationSection) return

    const addButton = Array.from(reservationSection.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Add standing allocation') as HTMLButtonElement | undefined
    expect(addButton).toBeTruthy()
    if (!addButton) return
    await act(async () => {
      addButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const projectInput = reservationSection.querySelector('select[aria-label="Reservation project"]') as HTMLSelectElement | null
    const generatorsInput = reservationSection.querySelector('input[aria-label="Reserved generators"]') as HTMLInputElement | null
    expect(projectInput).toBeTruthy()
    expect(generatorsInput).toBeTruthy()
    if (!projectInput || !generatorsInput) return

    await setFieldValue(projectInput, 'project-1')
    await setFieldValue(generatorsInput, '4')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      capacity_planning: expect.objectContaining({
        reservations: [
          expect.objectContaining({ project_id: 'project-1', reserved_generators: 4 }),
        ],
      }),
    }))
  })

  it('applies live pod capacity to the generator cpu, memory, max vusers, and available generators fields when requested manually', async () => {
    apiMock.getSystemSettings.mockResolvedValue({
      general: {
        api_endpoint: ':8080',
        max_concurrent_tests: 10,
        metrics_interval_seconds: 1,
      },
      thresholds: {
        max_error_rate_pct: undefined,
        max_p99_latency_ms: undefined,
        max_avg_server_processing_ms: undefined,
        max_avg_transfer_ms: undefined,
      },
      capacity_planning: {
        headroom_pct: 20,
        generator: {
          cpu_cores: 6,
          memory_mb: 12288,
          network_mbps: 1000,
          max_vusers: 12000,
        },
        availability: {
          source: 'configured',
          configured_available_generators: 3,
        },
      },
      notifications: {
        webhooks: [],
      },
      auth: {
        mode: 'dev',
        provider_name: '',
        login_url: '',
        logout_url: '',
        user_header: 'X-Auth-Request-User',
        name_header: 'X-Auth-Request-Name',
        email_header: 'X-Auth-Request-Email',
        roles_header: 'X-APEXLoad-Roles',
        project_roles_header: 'X-APEXLoad-Project-Roles',
      },
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    await selectSettingsSubnav(capacitySection, 'Generator profile')

    const livePresetButton = Array.from(capacitySection.querySelectorAll('button')).find(button => button.textContent?.includes('Live Pod Capacity'))
    expect(livePresetButton).toBeTruthy()
    if (!livePresetButton) return

    await act(async () => {
      livePresetButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const maxVUsersInput = findSettingInput(capacitySection, 'Generator Max VUsers')
    const cpuCoresInput = findSettingInput(capacitySection, 'Generator CPU (cores)')
    const memoryInput = findSettingInput(capacitySection, 'Generator Memory (MB)')

    await selectSettingsSubnav(capacitySection, 'Availability')
    const availableGeneratorsInput = findSettingInput(capacitySection, 'Configured Available Generators')

    expect(cpuCoresInput?.value).toBe('2')
    expect(memoryInput?.value).toBe('4096')
    expect(maxVUsersInput?.value).toBe('8000')
    expect(availableGeneratorsInput?.value).toBe('2')
    expect(container.textContent).toContain('CPU set to 2')
    expect(container.textContent).toContain('memory set to 4,096 MB')
    expect(apiMock.getSystemInventory).toHaveBeenCalledTimes(1)
  })

  it('preserves manual generator network_mbps and omitted pod-limit drafts across Live Pod Capacity', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')!
    await selectSettingsSubnav(capacitySection, 'Generator profile')

    const networkInput = findSettingInput(capacitySection, 'Generator Network (Mbps)')!
    await setFieldValue(networkInput, '')
    expect(networkInput.getAttribute('aria-invalid')).toBe('true')

    const livePresetButton = () => Array.from(capacitySection.querySelectorAll('button')).find(button => button.textContent?.includes('Live Pod Capacity'))!
    await act(async () => {
      livePresetButton().dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // Pods report CPU/memory limits, so those update while manual network_mbps stays untouched.
    expect(findSettingInput(capacitySection, 'Generator CPU (cores)')!.value).toBe('2')
    expect(findSettingInput(capacitySection, 'Generator Memory (MB)')!.value).toBe('4096')
    expect(findSettingInput(capacitySection, 'Generator Max VUsers')!.value).toBe('8000')
    expect(findSettingInput(capacitySection, 'Generator Network (Mbps)')!.value).toBe('')
    expect(findSettingInput(capacitySection, 'Generator Network (Mbps)')!.getAttribute('aria-invalid')).toBe('true')

    // Pods omitting CPU/memory limits must not wipe pending CPU/memory drafts.
    apiMock.getSystemInventory.mockResolvedValueOnce({
      execution_mode: 'distributed',
      controller: {
        id: 'controller-1',
        status: 'healthy',
        address: ':8080',
        version: '0.1.0',
        execution_mode: 'distributed',
      },
      generators: [
        {
          target: 'apexload-generator-0.apexload-generator:9090',
          generator_id: 'apexload-generator-0',
          status: 'connected',
          available_capacity: 6000,
          active_vusers: 0,
          cpu_percent: 5,
          memory_bytes: 64 * 1024 * 1024,
          goroutine_count: 80,
          max_vusers: 6000,
        },
      ],
    })
    const cpuInput = findSettingInput(capacitySection, 'Generator CPU (cores)')!
    const memInput = findSettingInput(capacitySection, 'Generator Memory (MB)')!
    const vusersInput = findSettingInput(capacitySection, 'Generator Max VUsers')!
    await setFieldValue(cpuInput, '')
    await setFieldValue(memInput, '')
    await setFieldValue(vusersInput, '')

    await act(async () => {
      livePresetButton().dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(findSettingInput(capacitySection, 'Generator CPU (cores)')!.value).toBe('')
    expect(findSettingInput(capacitySection, 'Generator CPU (cores)')!.getAttribute('aria-invalid')).toBe('true')
    expect(findSettingInput(capacitySection, 'Generator Memory (MB)')!.value).toBe('')
    expect(findSettingInput(capacitySection, 'Generator Memory (MB)')!.getAttribute('aria-invalid')).toBe('true')
    expect(findSettingInput(capacitySection, 'Generator Network (Mbps)')!.value).toBe('')
    expect(findSettingInput(capacitySection, 'Generator Max VUsers')!.value).toBe('6000')
    expect(container.textContent).not.toContain('CPU set to')
    expect(container.textContent).not.toContain('memory set to')
    expect(container.textContent).toContain('Unchanged: CPU (pods omitted limit), memory (pods omitted limit)')
    await selectSettingsSubnav(capacitySection, 'Availability')
    expect(findSettingInput(capacitySection, 'Configured Available Generators')!.value).toBe('1')
  })

  it('loads project compliance defaults and saves edited redaction rules and quotas', async () => {
    projectApiMock.updateProject.mockImplementation(async (id: string, data: { name: string; settings?: { redaction_rules?: Array<{ name?: string; pattern: string; replacement?: string }>; max_concurrent_tests?: number; max_vusers?: number } }) => ({
      id,
      name: data.name,
      settings: data.settings,
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T12:00:00Z',
    }))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Projects & compliance')

    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    expect(projectSection?.textContent).toContain('Customer Portal')
    if (!projectSection) return

    await selectSettingsSubnav(projectSection, 'Limits')
    const quotaInputs = Array.from(projectSection.querySelectorAll('input')).filter(input => input.placeholder === 'Unlimited') as HTMLInputElement[]
    expect(quotaInputs).toHaveLength(4)
    if (quotaInputs.length !== 4) return

    await setFieldValue(quotaInputs[0], '3')
    await setFieldValue(quotaInputs[1], '400')
    await setFieldValue(quotaInputs[2], '150')
    await setFieldValue(quotaInputs[3], '30')

    await selectSettingsSubnav(projectSection, 'Redaction rules')
    expect(projectSection.textContent).toContain('Project redaction rules')
    const addRuleButton = findButton('Add Rule')
    expect(addRuleButton).toBeTruthy()
    if (!addRuleButton) return

    await act(async () => {
      addRuleButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const ruleCards = Array.from(projectSection.querySelectorAll('.project-redaction-rule-card'))
    expect(ruleCards).toHaveLength(2)
    const secondRuleInputs = ruleCards[1].querySelectorAll('input')
    const secondRulePattern = ruleCards[1].querySelector('textarea') as HTMLTextAreaElement | null
    expect(secondRuleInputs).toHaveLength(2)
    expect(secondRulePattern).toBeTruthy()
    if (secondRuleInputs.length < 2 || !secondRulePattern) return

    await setFieldValue(secondRuleInputs[0] as HTMLInputElement, 'account token')
    await setFieldValue(secondRuleInputs[1] as HTMLInputElement, '[ACCOUNT]')
    await setFieldValue(secondRulePattern, 'account-[A-Z0-9]+')

    const saveButton = findButton('Save redaction rules')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(projectApiMock.updateProject).toHaveBeenCalledWith('project-1', {
      name: 'Customer Portal',
      settings: {
        redaction_rules: [
          {
            name: 'customer id',
            pattern: 'customer-[0-9]+',
          },
          {
            name: 'account token',
            pattern: 'account-[A-Z0-9]+',
            replacement: '[ACCOUNT]',
          },
        ],
        max_concurrent_tests: 3,
        max_vusers: 400,
        max_vusers_per_test: 150,
        max_test_duration_minutes: 30,
        github: {
          enabled: false,
          allowed_repos: [],
          allowed_branches: [],
          path_template: '',
          require_pull_request: true,
          allow_direct_commit: false,
          allow_import: true,
          allow_push: true,
          bulk_sync_enabled: false,
          auto_sync_enabled: false,
          checks_enabled: false,
          app_installation_id: undefined,
          default_repo: '',
          default_branch: '',
          default_sync_directory: '',
          automation_identity: '',
        },
      },
    })
    expect(container.textContent).toContain('Saved project governance defaults for Customer Portal.')
    expect(projectContextMock.updateProject).toHaveBeenCalledWith(
      'project-1',
      expect.objectContaining({ name: 'Customer Portal' }),
    )
  })

  it('preserves an existing GitHub automation_identity when saving project governance defaults', async () => {
    seedProjectCatalog([
        {
          id: 'project-1',
          name: 'Customer Portal',
          settings: {
            max_concurrent_tests: 2,
            max_vusers: 250,
            redaction_rules: [
              {
                name: 'customer id',
                pattern: 'customer-[0-9]+',
              },
            ],
            github: {
              enabled: true,
              automation_identity: 'apexload-bot',
              default_repo: 'org/perf-scripts',
            },
          },
          created_at: '2026-05-15T00:00:00Z',
          updated_at: '2026-05-15T00:00:00Z',
        },
      ])
    projectApiMock.updateProject.mockImplementation(async (id: string, data: { name: string; settings?: ProjectSettings }) => ({
      id,
      name: data.name,
      settings: data.settings,
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T12:00:00Z',
    }))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Projects & compliance')

    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return

    // The automation identity loaded from the project policy is shown in the form
    // and round-trips back out on save (regression: it used to be dropped).
    await selectSettingsSubnav(projectSection, 'GitHub policy')
    const identityInput = Array.from(projectSection.querySelectorAll('input')).find(
      input => input.value === 'apexload-bot',
    ) as HTMLInputElement | undefined
    expect(identityInput).toBeDefined()

    await selectSettingsSubnav(projectSection, 'Limits')
    const quotaInputs = Array.from(projectSection.querySelectorAll('input')).filter(input => input.placeholder === 'Unlimited') as HTMLInputElement[]
    expect(quotaInputs).toHaveLength(4)
    if (quotaInputs.length !== 4) return
    await setFieldValue(quotaInputs[1], '300')

    const saveButton = findButton('Save Project Governance')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(projectApiMock.updateProject).toHaveBeenCalledTimes(1)
    expect(projectApiMock.updateProject.mock.calls[0][1].settings?.max_vusers).toBe(300)
    const savedPolicy = projectApiMock.updateProject.mock.calls[0][1].settings?.github
    expect(savedPolicy?.automation_identity).toBe('apexload-bot')
  })

  // Invariant, not a single field: a governance save that never touches the GitHub
  // form must round-trip the project's stored GitHub policy in full. Both known
  // regressions here (dropped automation_identity, destroyed Actions trust policy)
  // were instances of that one invariant, and pinning them field-by-field cannot
  // catch the next field that gets left out of buildProjectGitHubDraft.
  //
  // Required<> is load-bearing at BOTH levels: adding a field to either policy
  // type without adding it to these fixtures is a compile error, and adding it
  // to the fixture without wiring it through the form fails the round-trip
  // assert. Required<T> is shallow, so the nested Actions policy needs its own
  // Required<GitHubActionsPolicy> annotation - without it the trust-boundary
  // claim below would only hold at the granularity of "the object still exists".
  it('round-trips every stored GitHub policy field through a governance save that does not touch the GitHub form', async () => {
    // GitHub Actions authorization is a separate trust boundary with no control
    // in this form at all; it must survive a source-policy save untouched. Every
    // field is populated because the narrowing ones (allowed_target_hosts,
    // allowed_protocols, allowed_environments, required_runner_environment)
    // widen what an Actions OIDC token may launch if they are silently dropped.
    const storedActionsPolicy: Required<GitHubActionsPolicy> = {
      enabled: true,
      issuer: 'https://token.actions.githubusercontent.com',
      server_url: 'https://github.com',
      audience: 'apexload',
      allowed_repository_ids: ['123456'],
      allowed_repositories: ['org/perf-scripts'],
      allowed_refs: ['refs/heads/main'],
      allowed_workflow_refs: ['org/perf-scripts/.github/workflows/load.yml@refs/heads/main'],
      allowed_environments: ['staging'],
      required_runner_environment: 'github-hosted',
      max_vusers: 500,
      max_duration_minutes: 30,
      allowed_protocols: ['http', 'grpc'],
      allowed_target_hosts: ['staging.internal.example.com'],
      checks_enabled: true,
      revision: 7,
      updated_at: '2026-05-14T00:00:00Z',
      updated_by: 'security-admin',
      validity_gate: 'suspect',
      allow_telemetry_policy_selection: true,
    }
    const storedGitHubPolicy: Required<GitHubProjectPolicy> = {
      enabled: true,
      allowed_repos: ['org/perf-scripts', 'org/other-scripts'],
      allowed_branches: ['main', 'release/*'],
      path_template: 'apexload/scripts/{project}/{ref_key}.json',
      // Deliberately the opposite of every form default, so a field that is
      // rebuilt from defaults instead of preserved shows up as a diff.
      require_pull_request: false,
      allow_direct_commit: true,
      allow_import: false,
      allow_push: false,
      bulk_sync_enabled: true,
      auto_sync_enabled: true,
      checks_enabled: true,
      app_installation_id: 12345678,
      automation_identity: 'apexload-bot',
      default_repo: 'org/perf-scripts',
      default_branch: 'main',
      default_sync_directory: 'apexload/scripts',
      actions: storedActionsPolicy,
    }
    // Expected must not alias the fixture the component reads: seedProjectCatalog
    // hands this very object to the component as selectedProject.settings.github,
    // so asserting against it directly would let an in-place mutation on the save
    // path change expected and actual together and stay invisible.
    const expectedGitHubPolicy = structuredClone(storedGitHubPolicy)

    seedProjectCatalog([
      {
        id: 'project-1',
        name: 'Customer Portal',
        settings: {
          max_concurrent_tests: 2,
          max_vusers: 250,
          redaction_rules: [
            {
              name: 'customer id',
              pattern: 'customer-[0-9]+',
            },
          ],
          github: storedGitHubPolicy,
        },
        created_at: '2026-05-15T00:00:00Z',
        updated_at: '2026-05-15T00:00:00Z',
      },
    ])
    projectApiMock.updateProject.mockImplementation(async (id: string, data: { name: string; settings?: ProjectSettings }) => ({
      id,
      name: data.name,
      settings: data.settings,
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T12:00:00Z',
    }))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Projects & compliance')

    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return

    // Edit an unrelated governance field only. The GitHub Policy subsection is
    // never opened, so nothing here is an intentional GitHub policy change.
    await selectSettingsSubnav(projectSection, 'Limits')
    const quotaInputs = Array.from(projectSection.querySelectorAll('input')).filter(input => input.placeholder === 'Unlimited') as HTMLInputElement[]
    expect(quotaInputs).toHaveLength(4)
    if (quotaInputs.length !== 4) return
    await setFieldValue(quotaInputs[1], '300')

    const saveButton = findButton('Save Project Governance')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(projectApiMock.updateProject).toHaveBeenCalledTimes(1)
    const savedSettings = projectApiMock.updateProject.mock.calls[0][1].settings
    // The intended edit landed, so the round-trip below is a real save and not a no-op.
    expect(savedSettings?.max_vusers).toBe(300)
    expect(savedSettings?.github).toEqual(expectedGitHubPolicy)
    // No key silently disappears from the persisted policy either, at the top
    // level or inside the Actions trust boundary.
    expect(Object.keys(savedSettings?.github ?? {}).sort()).toEqual(Object.keys(expectedGitHubPolicy).sort())
    expect(Object.keys(savedSettings?.github?.actions ?? {}).sort()).toEqual(Object.keys(expectedGitHubPolicy.actions).sort())
  })

  it('disables project governance actions when effective RBAC denies project management', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'projects_and_folders',
          name: 'Projects and Folders',
          description: 'Project catalog.',
          operations: [
            { id: 'view_projects', label: 'View projects', allowed: true, grant_source: 'project' },
            { id: 'manage_projects', label: 'Manage projects', allowed: false },
          ],
        },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return

    const newProjectInput = Array.from(projectSection.querySelectorAll('input')).find(input => input.placeholder?.includes('Create project')) as HTMLInputElement | undefined
    expect(newProjectInput).toBeTruthy()
    if (!newProjectInput) return
    await setFieldValue(newProjectInput, 'Restricted Project')

    expect(findButton('Add Project')?.disabled).toBe(true)
    await selectSettingsSubnav(projectSection, 'Redaction rules')
    expect(findButton('Add Rule')?.disabled).toBe(true)
    expect(projectSection.textContent).toContain('Current session can view this project but cannot change project governance.')

    await selectSettingsSubnav(projectSection, 'Limits')
    const quotaInputs = Array.from(projectSection.querySelectorAll('input')).filter(input => input.placeholder === 'Unlimited') as HTMLInputElement[]
    expect(quotaInputs).toHaveLength(4)
    if (quotaInputs.length !== 4) return

    await setFieldValue(quotaInputs[0], '3')
    const saveButton = findButton('Save Project Governance')
    expect(saveButton?.disabled).toBe(true)
    expect(projectApiMock.updateProject).not.toHaveBeenCalled()
  })

  it('creates projects through the scoped project context used by the sidebar', async () => {
    const created = {
      id: 'project-new',
      name: 'New Project',
      domain_id: 'default',
      created_at: '2026-07-20T00:00:00Z',
      updated_at: '2026-07-20T00:00:00Z',
    }
    projectContextMock.createAndSelectProject.mockResolvedValue(created)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    const input = Array.from(projectSection?.querySelectorAll('input') || [])
      .find(candidate => candidate.placeholder?.includes('Create project')) as HTMLInputElement | undefined
    expect(input).toBeTruthy()
    if (!input) return

    await setFieldValue(input, 'New Project')
    await act(async () => {
      findButton('Add Project')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(projectContextMock.createAndSelectProject).toHaveBeenCalledWith({ name: 'New Project', domain_id: undefined })
    expect(projectApiMock.createProject).not.toHaveBeenCalled()
    expect(projectSection?.textContent).toContain('2 projects')
    expect(projectSection?.textContent).toContain('New Project')
  })

  it('does not report unsaved changes for a project that has per-pool quotas (no edits)', async () => {
    seedProjectCatalog([
        {
          id: 'project-pool',
          name: 'Pooled Project',
          settings: {
            max_concurrent_tests: 2,
            max_vusers: 250,
            redaction_rules: [
              {
                name: 'customer id',
                pattern: 'customer-[0-9]+',
              },
            ],
            // A drift-revealing GitHub policy: whitespace in trimmed fields and OMITTED
            // `?? true` fields (require_pull_request/allow_import/allow_push). For the
            // baseline to read clean post-fix, projectGitHubDraftFromPolicy must trim
            // those fields and apply the same defaults as loadProjectGitHubDraft +
            // buildProjectGitHubDraft — so this pins the normalizer, not just pool_quotas.
            github: {
              enabled: true,
              allowed_repos: ['org/repo-a', 'org/repo-b'],
              allowed_branches: ['main'],
              path_template: '  scripts/{name}.json  ',
              allow_direct_commit: true,
              bulk_sync_enabled: true,
              checks_enabled: true,
              app_installation_id: 12345,
              default_repo: '  org/repo-a  ',
              default_branch: 'main',
              default_sync_directory: '  scripts  ',
              // This server-owned policy is preserved by the form but not
              // edited here. It must participate symmetrically in the saved
              // baseline and live draft or Settings starts falsely dirty.
              actions: {
                updated_at: '0001-01-01T00:00:00Z',
              },
            },
            pool_quotas: { 'pool-east': { max_vusers: 500, max_concurrent_tests: 3 } },
          },
          created_at: '2026-05-15T00:00:00Z',
          updated_at: '2026-05-15T00:00:00Z',
        },
      ])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return

    await selectSettingsSubnav(projectSection, 'Limits')

    // The dirty-check baseline must include pool_quotas symmetrically with the draft;
    // otherwise the governance Save button is permanently enabled (always "dirty")
    // for any project that has per-pool quotas, even with no edits.
    const saveButton = findButton('Save Project Governance')
    expect(saveButton?.disabled).toBe(true)
    expect(projectApiMock.updateProject).not.toHaveBeenCalled()
  })

  it('keeps a committed non-active project over a stale settings catalog read', () => {
    const active = {
      id: 'project-active',
      name: 'Active Project',
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    } as Project
    const stale = {
      id: 'project-secondary',
      name: 'Secondary Project',
      settings: { max_vusers: 100 },
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    } as Project
    const committed = {
      ...stale,
      name: 'Secondary Project Renamed',
      settings: { max_vusers: 300 },
      updated_at: '2026-05-16T00:00:00Z',
    }
    const committedById = new Map([[committed.id, committed]])

    const reconciled = reconcileSettingsProjectSnapshots([active, stale], committedById)

    expect(reconciled.find(project => project.id === committed.id)).toEqual(committed)
    expect(committedById.get(committed.id)).toEqual(committed)
  })

  it('routes a non-active project governance save through the authoritative project context', async () => {
    const active = {
      id: 'project-active',
      name: 'Active Project',
      settings: {},
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    const secondary = {
      id: 'project-secondary',
      name: 'Secondary Project',
      settings: { max_vusers: 100 },
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    const updated = {
      ...secondary,
      settings: {
        ...secondary.settings,
        max_vusers: 300,
      },
      updated_at: '2026-05-16T00:00:00Z',
    }
    projectContextMock.activeProject = active
    projectContextMock.updateProject.mockResolvedValue(updated)
    seedProjectCatalog([active, secondary])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return
    const secondaryButton = Array.from(projectSection.querySelectorAll<HTMLButtonElement>('.settings-app-card'))
      .find(button => button.textContent?.includes(secondary.name))
    await act(async () => secondaryButton?.click())
    await selectSettingsSubnav(projectSection, 'Limits')
    const maxVUsersInput = findSettingInput(projectSection, 'Project Max VUsers')
    expect(maxVUsersInput).toBeTruthy()
    if (!maxVUsersInput) return
    await setFieldValue(maxVUsersInput, '300')
    await act(async () => findButton('Save Project Governance')?.click())
    await flushPromises()

    expect(projectContextMock.updateProject).toHaveBeenCalledWith(
      secondary.id,
      expect.objectContaining({
        settings: expect.objectContaining({ max_vusers: 300 }),
      }),
    )
    expect(projectApiMock.updateProject).not.toHaveBeenCalled()
    expect(findSettingInput(projectSection, 'Project Max VUsers')?.value).toBe('300')
  })

  it('commits an authoritative pool-quota response through the project context', async () => {
    const active = {
      id: 'project-active',
      name: 'Active Project',
      settings: {},
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    const original = {
      id: 'project-pool',
      name: 'Pooled Project',
      settings: { pool_quotas: { 'pool-east': { max_vusers: 100 } } },
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    const updated = {
      ...original,
      settings: { pool_quotas: { 'pool-east': { max_vusers: 250 } } },
      updated_at: '2026-05-16T00:00:00Z',
    }
    projectContextMock.activeProject = active
    seedProjectCatalog([active, original])
    projectApiMock.updateProject.mockResolvedValue(updated)
    projectContextMock.updateProject.mockResolvedValue(updated)
    fleetApiMock.listFleetPools.mockResolvedValue({ fleet_pools: [{ id: 'pool-east', name: 'East', status: 'active' }], count: 1 })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return
    const pooledProject = Array.from(projectSection.querySelectorAll<HTMLButtonElement>('.settings-app-card'))
      .find(button => button.textContent?.includes(original.name))
    await act(async () => pooledProject?.click())
    await selectSettingsSubnav(projectSection, 'Limits')

    const quotaInput = projectSection.querySelector<HTMLInputElement>('.pp-row input[type="number"]')
    expect(quotaInput).toBeTruthy()
    if (!quotaInput) return
    await setFieldValue(quotaInput, '250')
    const saveQuota = Array.from(projectSection.querySelectorAll('button'))
      .find(button => button.textContent === 'Save pool quotas') as HTMLButtonElement | undefined
    await act(async () => saveQuota?.click())
    await flushPromises()

    expect(projectContextMock.updateProject).toHaveBeenCalledWith(
      original.id,
      expect.objectContaining({ settings: updated.settings }),
    )
    expect(projectApiMock.updateProject).not.toHaveBeenCalled()
  })

	it.each(['unchanged', 'recheck', 'unmount'] as const)('fences a compound project and pool-quota save when authority is %s', async (transition) => {
		const original = {
			id: 'project-pool',
			name: 'Pooled Project',
			settings: {
				max_vusers: 100,
				pool_quotas: { 'pool-east': { max_vusers: 100 } },
			},
			created_at: '2026-05-15T00:00:00Z',
			updated_at: '2026-05-15T00:00:00Z',
		}
		projectContextMock.activeProject = original
		seedProjectCatalog([original])
		const updatedProject = (id: string, data: { name: string; settings?: ProjectSettings }) => ({
			...original,
			id,
			name: data.name,
			settings: data.settings,
			updated_at: '2026-05-16T00:00:00Z',
		})
		let finishCompliance: (() => void) | undefined
		projectApiMock.updateProject
			.mockImplementation(async (id: string, data: { name: string; settings?: ProjectSettings }) => updatedProject(id, data))
			.mockImplementationOnce((id: string, data: { name: string; settings?: ProjectSettings }) => (
				new Promise(resolve => { finishCompliance = () => resolve(updatedProject(id, data)) })
			))
		fleetApiMock.listFleetPools.mockResolvedValue({ fleet_pools: [{ id: 'pool-east', name: 'East', status: 'active' }], count: 1 })

		const render = (pending: boolean) => renderWithSettingsTopbar(root, (
			<SettingsPage theme="dark" onThemeChange={vi.fn()} authorityRefreshPending={pending} />
		))
		await act(async () => render(false))
		await flushPromises()
		await flushPromises()
		await selectTopLevelSettingsTab('Projects & compliance')
		const projectSection = container.querySelector('#settings-section-projects')
		expect(projectSection).toBeTruthy()
		if (!projectSection) return
		await selectSettingsSubnav(projectSection, 'Limits')

		const governanceInputs = Array.from(projectSection.querySelectorAll<HTMLInputElement>('input'))
			.filter(input => input.placeholder === 'Unlimited')
		const quotaInput = projectSection.querySelector<HTMLInputElement>('.pp-row input[type="number"]')
		expect(governanceInputs).toHaveLength(4)
		expect(quotaInput).toBeTruthy()
		if (governanceInputs.length !== 4 || !quotaInput) return
		await setFieldValue(governanceInputs[1], '300')
		await setFieldValue(quotaInput, '250')

		const saveAll = findButton('Save pending settings')
		expect(saveAll?.disabled).toBe(false)
		await act(async () => saveAll?.click())
		expect(projectApiMock.updateProject).toHaveBeenCalledTimes(1)
		if (transition === 'recheck') {
			await act(async () => render(true))
		} else if (transition === 'unmount') {
			await act(async () => root.render(null))
		}
		if (!finishCompliance) throw new Error('Project compliance write did not start')
		await act(async () => finishCompliance?.())
		await flushPromises()
		await flushPromises()

		if (transition !== 'unchanged') {
			expect(projectApiMock.updateProject).toHaveBeenCalledTimes(1)
			if (transition === 'recheck') {
				await act(async () => render(false))
				expect(quotaInput.value).toBe('250')
			}
			return
		}

		expect(projectApiMock.updateProject).toHaveBeenCalledTimes(2)
		const firstSettings = projectApiMock.updateProject.mock.calls[0][1].settings as ProjectSettings
		const secondSettings = projectApiMock.updateProject.mock.calls[1][1].settings as ProjectSettings
		expect(firstSettings.max_vusers).toBe(300)
		expect(firstSettings.pool_quotas?.['pool-east']?.max_vusers).toBe(100)
		expect(secondSettings.max_vusers).toBe(300)
		expect(secondSettings.pool_quotas?.['pool-east']?.max_vusers).toBe(250)
	})

  it('blocks saving project compliance when a rule is missing its regex pattern', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()
    await flushPromises()

    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return

    await selectSettingsSubnav(projectSection, 'Redaction rules')
    const addRuleButton = findButton('Add Rule')
    expect(addRuleButton).toBeTruthy()
    if (!addRuleButton) return

    await act(async () => {
      addRuleButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const ruleCards = Array.from(projectSection.querySelectorAll('.project-redaction-rule-card'))
    const secondRuleInputs = ruleCards[1].querySelectorAll('input')
    expect(secondRuleInputs).toHaveLength(2)
    if (secondRuleInputs.length < 1) return

    await setFieldValue(secondRuleInputs[0] as HTMLInputElement, 'broken rule')

    await flushPromises()

    const saveButton = findButton('Save redaction rules')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    expect(saveButton.disabled).toBe(true)
    expect(projectApiMock.updateProject).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Redaction rule 2 needs a regex pattern.')
  })

  it('saves trusted-header auth settings through system settings', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Authentication')

    const authModeSelect = findSettingSelect(generalSection, 'Access Control Mode')
    expect(authModeSelect).toBeTruthy()
    if (!authModeSelect) return

    await setFieldValue(authModeSelect, 'trusted_headers')

    // Trusted headers without a proxy gate is refused before save, mirroring the
    // controller's production boot check. Post-blur validation reveals the inline
    // field error once Trusted Proxy CIDRs leaves focus.
    expect(findButton('Save pending settings')?.hasAttribute('disabled')).toBe(true)

    const trustedProxyCIDRs = findSettingInput(generalSection, 'Trusted Proxy CIDRs')
    expect(trustedProxyCIDRs).toBeTruthy()
    if (!trustedProxyCIDRs) return
    await setFieldValue(trustedProxyCIDRs, '')
    expect(generalSection.textContent).toContain('requires a trusted proxy CIDR allowlist')
    await setFieldValue(trustedProxyCIDRs, '10.0.0.0/8')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      auth: expect.objectContaining({
        mode: 'trusted_headers',
        provider_name: '',
        login_url: '',
        logout_url: '',
        trusted_proxy_cidrs: ['10.0.0.0/8'],
        user_header: 'X-Auth-Request-User',
        roles_header: 'X-APEXLoad-Roles',
        project_roles_header: 'X-APEXLoad-Project-Roles',
      }),
    }))
    expect(generalSection.textContent).toContain('Microsoft Entra ID Troubleshooting')
    expect(generalSection.textContent).toContain('Subject Header Check')
    expect(generalSection.textContent).toContain('Role Header Check')
    expect(container.textContent).toContain('Settings saved.')
  })

  it('prevents selecting browser-only auth modes from the embedded desktop settings', async () => {
    ;(window as BridgeWindow).go = { main: { App: {} } }
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    await selectGeneralSubnav(generalSection, 'Authentication')
    const authModeSelect = findSettingSelect(generalSection, 'Access Control Mode')
    expect(authModeSelect?.querySelector<HTMLOptionElement>('option[value="oidc"]')?.disabled).toBe(true)
    expect(authModeSelect?.querySelector<HTMLOptionElement>('option[value="trusted_headers"]')?.disabled).toBe(true)
    expect(authModeSelect?.querySelector<HTMLOptionElement>('option[value="local"]')?.disabled).toBe(false)
    expect(generalSection.textContent).toContain('Local Test Login and Dev Bypass work in the embedded desktop workspace')
  })

  it('distinguishes a saved auth mode awaiting restart from the active runtime mode', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)
    const onThemeChange = vi.fn()

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          theme="dark"
          onThemeChange={onThemeChange}
          authStatus={{ enabled: false, mode: 'dev', authenticated: false }}
        />,
      )
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    await selectGeneralSubnav(generalSection, 'Authentication')

    const authModeSelect = findSettingSelect(generalSection, 'Access Control Mode')
    expect(authModeSelect).toBeTruthy()
    if (!authModeSelect) return
    await setFieldValue(authModeSelect, 'local')

    expect(generalSection.textContent).toContain('Draft: Local Test Login')
    expect(generalSection.querySelector('[data-testid="auth-mode-restart-pending"]')).toBeNull()

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const restartPending = generalSection.querySelector('[data-testid="auth-mode-restart-pending"]')
    expect(restartPending?.textContent).toContain('Authentication restart pending.')
    expect(restartPending?.textContent).toContain('Saved mode: Local Test Login.')
    expect(restartPending?.textContent).toContain('Active runtime mode: Dev Bypass.')
    expect(generalSection.textContent).toContain('Saved: Local Test Login')

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          theme="dark"
          onThemeChange={onThemeChange}
          authStatus={{ enabled: true, mode: 'local', authenticated: false }}
        />,
      )
    })

    expect(generalSection.querySelector('[data-testid="auth-mode-restart-pending"]')).toBeNull()
  })

  it('disables settings, access handoff, and audit actions when effective RBAC denies them', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: 'Controller-wide settings.',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Update settings', allowed: false },
          ],
        },
        {
          id: 'identity_and_audit',
          name: 'Identity, Service Accounts, and Audit',
          description: 'Identity operations.',
          operations: [
            { id: 'view_audit', label: 'View audit events', allowed: false },
            { id: 'manage_service_accounts', label: 'Manage service accounts', allowed: false },
          ],
        },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    const apiEndpointInput = findSettingInput(generalSection, 'API Endpoint')
    expect(apiEndpointInput).toBeTruthy()
    if (!apiEndpointInput) return
    await setFieldValue(apiEndpointInput, ':9090')

    const saveButton = findButton('Save pending settings')
    const resetButton = findButton('Reset All Settings to Defaults')
    expect(saveButton?.disabled).toBe(true)
    expect(resetButton?.disabled).toBe(true)
    expect(container.textContent).toContain('Read-only view: Current session can view deployment settings but cannot save global configuration changes.')

    await selectGeneralSubnav(generalSection, 'Governance')
    expect(findSettingsSubnavButton(generalSection, 'Schedule defaults')?.getAttribute('aria-selected')).toBe('true')
    expect(generalSection.textContent).toContain('Global Settings Permission Required')

    await selectSettingsSubnav(generalSection, 'Script imports')
    const migrationPolicyInput = findSettingInput(generalSection, 'Allow source secret migration')
    expect(migrationPolicyInput?.disabled).toBe(true)
    expect(generalSection.textContent).toContain('Only a system administrator can change script import policy.')

    await selectSettingsSubnav(generalSection, 'Service account APIs')
    expect(generalSection.textContent).toContain('Built-in role matrix')
    expect(generalSection.textContent).toContain('Service-account API keys require key-management access.')
    expect(findButton('Manage service accounts')).toBeUndefined()
    expect(generalSection.textContent).toContain('Simulating another principal’s permissions requires system administrator access.')

    await selectSettingsSubnav(generalSection, 'Governance audit')
    expect(generalSection.textContent).toContain('Governance audit')
    expect(findButton('Export matching events CSV')?.disabled).toBe(true)
  })

  it('lets audit viewers navigate to read-only governance while system mutations stay disabled', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: 'Controller-wide settings.',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Update settings', allowed: false },
          ],
        },
        {
          id: 'identity_and_audit',
          name: 'Identity, Service Accounts, and Audit',
          description: 'Identity operations.',
          operations: [
            { id: 'view_audit', label: 'View audit events', allowed: true, grant_source: 'global' },
            { id: 'manage_service_accounts', label: 'Manage service accounts', allowed: false },
          ],
        },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    const apiEndpointInput = findSettingInput(generalSection, 'API Endpoint')
    expect(apiEndpointInput?.closest('fieldset')?.disabled).toBe(true)

    const usageButton = findGeneralSubnavButton(generalSection, 'Usage')
    await act(async () => usageButton?.click())
    expect(findButton('Refresh Usage')?.disabled).toBe(false)
    expect(findButton('Export usage CSV')?.disabled).toBe(false)
    expect(findButton('Capture Snapshot')?.disabled).toBe(true)

    const governanceButton = findGeneralSubnavButton(generalSection, 'Governance')
    expect(governanceButton?.closest('fieldset')).toBeNull()
    await act(async () => governanceButton?.click())
    expect(governanceButton?.getAttribute('aria-selected')).toBe('true')

    const auditButton = findSettingsSubnavButton(generalSection, 'Governance audit')
    expect(auditButton?.closest('fieldset')).toBeNull()
    await act(async () => auditButton?.click())
    expect(auditButton?.getAttribute('aria-selected')).toBe('true')

    const auditPanel = generalSection.querySelector('#settings-governance-panel-recent-audit-events')
    expect(auditPanel?.hasAttribute('hidden')).toBe(false)
    expect(findButton('Export matching events CSV')?.disabled).toBe(false)
    expect(Array.from(auditPanel?.querySelectorAll('input') || []).every(input => !(input as HTMLInputElement).disabled)).toBe(true)
  })

  it('saves native OIDC auth settings through system settings', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Authentication')

    const authModeSelect = findSettingSelect(generalSection, 'Access Control Mode')
    expect(authModeSelect).toBeTruthy()
    if (!authModeSelect) return

    await setFieldValue(authModeSelect, 'oidc')

    const issuerInput = findSettingInput(generalSection, 'Issuer URL')
    const clientIDInput = findSettingInput(generalSection, 'Client ID')
    const redirectURLInput = findSettingInput(generalSection, 'Redirect URL')
    expect(issuerInput).toBeTruthy()
    expect(clientIDInput).toBeTruthy()
    expect(redirectURLInput).toBeTruthy()
    if (!issuerInput || !clientIDInput || !redirectURLInput) return

    // An invalid issuer is reported on the field itself, not only in a detached list.
    await setFieldValue(issuerInput, 'ftp://login.example.test')
    expect(issuerInput.getAttribute('aria-invalid')).toBe('true')
    expect(document.getElementById(issuerInput.getAttribute('aria-describedby') || '')?.textContent).toMatch(/Issuer URL/)

    await setFieldValue(issuerInput, 'https://login.example.test/tenant/v2.0')
    expect(issuerInput.getAttribute('aria-invalid')).toBeNull()
    await setFieldValue(clientIDInput, 'apexload-dashboard')
    await setFieldValue(redirectURLInput, 'https://apexload.example.test/api/v1/auth/callback')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      auth: expect.objectContaining({
        mode: 'oidc',
        issuer_url: 'https://login.example.test/tenant/v2.0',
        client_id: 'apexload-dashboard',
        client_secret_env_var: 'APEXLOAD_OIDC_CLIENT_SECRET',
        redirect_url: 'https://apexload.example.test/api/v1/auth/callback',
        scopes: ['openid', 'profile', 'email'],
        roles_claim: 'roles',
        project_roles_claim: 'project_roles',
        session_secret_env_var: 'APEXLOAD_AUTH_SESSION_SECRET',
      }),
    }))
    expect(generalSection.textContent).toContain('Native OIDC Session Flow')
    expect(container.textContent).toContain('Settings saved.')
  })

  it('applies OIDC provider presets without overwriting deployment-specific values', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Authentication')

    const authModeSelect = findSettingSelect(generalSection, 'Access Control Mode')
    expect(authModeSelect).toBeTruthy()
    if (!authModeSelect) return

    await setFieldValue(authModeSelect, 'oidc')

    const issuerInput = findSettingInput(generalSection, 'Issuer URL')
    const clientIDInput = findSettingInput(generalSection, 'Client ID')
    const redirectURLInput = findSettingInput(generalSection, 'Redirect URL')
    expect(issuerInput).toBeTruthy()
    expect(clientIDInput).toBeTruthy()
    expect(redirectURLInput).toBeTruthy()
    if (!issuerInput || !clientIDInput || !redirectURLInput) return

    await setFieldValue(issuerInput, 'https://idp.example.test/tenant')
    await setFieldValue(clientIDInput, 'existing-client')
    await setFieldValue(redirectURLInput, 'https://apexload.example.test/api/v1/auth/callback')

    const entraPresetButton = findButton('Microsoft Entra ID OIDC')
    expect(entraPresetButton).toBeTruthy()
    if (!entraPresetButton) return

    await act(async () => {
      entraPresetButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const providerInput = findSettingInput(generalSection, 'Provider Label')
    const scopesInput = findSettingInput(generalSection, 'Scopes')
    const rolesClaimInput = findSettingInput(generalSection, 'Roles Claim')
    const projectRolesClaimInput = findSettingInput(generalSection, 'Project Roles Claim')
    const logoutInput = findSettingInput(generalSection, 'Post-Logout Redirect URL')

    expect(providerInput?.value).toBe('Microsoft Entra ID')
    expect(providerInput?.readOnly).toBe(true)
    expect(scopesInput).toBeFalsy()
    expect(rolesClaimInput).toBeFalsy()
    expect(projectRolesClaimInput).toBeFalsy()
    expect(logoutInput?.value).toBe(window.location.protocol === 'https:' ? window.location.origin + '/?signed_out=1' : '')
    expect(findSettingInput(generalSection, 'Issuer URL')).toBeFalsy()
    const tenantInput = generalSection.querySelector<HTMLInputElement>('input[aria-label="Tenant ID"]')!
    const cloudSelect = generalSection.querySelector<HTMLSelectElement>('select[aria-label="Microsoft cloud"]')!
    const issuerOutput = generalSection.querySelector('output[aria-label="Derived issuer"]')
    expect(issuerOutput?.textContent).toBe('Enter a valid tenant ID to see the issuer URL.')
    const tenant = 'a1234567-1234-1234-1234-123456789abc'
    await setFieldValue(tenantInput, tenant.toUpperCase())
    expect(issuerOutput?.textContent).toBe(`https://login.microsoftonline.com/${tenant}/v2.0`)
    await setFieldValue(cloudSelect, 'usgov')
    expect(issuerOutput?.textContent).toBe(`https://login.microsoftonline.us/${tenant}/v2.0`)
    await setFieldValue(cloudSelect, 'china')
    expect(issuerOutput?.textContent).toBe(`https://login.partner.microsoftonline.cn/${tenant}/v2.0`)
    expect(clientIDInput.value).toBe('existing-client')
    expect(redirectURLInput.value).toBe('https://apexload.example.test/api/v1/auth/callback')
    expect(generalSection.textContent).toContain('Microsoft Entra derives the issuer from the tenant ID and cloud.')

    const genericPresetButton = findButton('Generic OIDC')!
    await act(async () => genericPresetButton.click())
    expect(findSettingInput(generalSection, 'Provider Label')?.readOnly).toBe(false)
  })

  it('shows dev-mode auth admin panels and links service-account management to Access', async () => {
    apiMock.listAuthServiceAccounts
      .mockResolvedValueOnce({
        service_accounts: [
          {
            id: 'svc-1',
            name: 'Nightly CI',
            description: 'Runs nightly smoke coverage',
            active: true,
            global_roles: ['viewer'],
            project_roles: { 'project-1': ['editor'] },
            created_at: '2026-05-16T00:00:00Z',
            updated_at: '2026-05-16T00:00:00Z',
          },
        ],
        count: 1,
      })
      .mockResolvedValueOnce({
        service_accounts: [
          {
            id: 'svc-1',
            name: 'Nightly CI',
            description: 'Runs nightly smoke coverage',
            active: true,
            global_roles: ['viewer'],
            project_roles: { 'project-1': ['editor'] },
            created_at: '2026-05-16T00:00:00Z',
            updated_at: '2026-05-16T00:00:00Z',
          },
          {
            id: 'svc-2',
            name: 'Release Automation',
            description: 'Runs release checks',
            active: true,
            global_roles: ['editor'],
            project_roles: {},
            created_at: '2026-05-16T02:00:00Z',
            updated_at: '2026-05-16T02:00:00Z',
          },
        ],
        count: 2,
      })
    apiMock.listAuthAuditEvents
      .mockResolvedValueOnce({
        events: [
          {
            id: 'audit-1',
            action: 'system.settings.update',
            actor_type: 'dev_mode',
            actor_subject: 'dev-mode',
            actor_display_name: 'Development Mode',
            resource_type: 'system_settings',
            resource_id: 'global',
            status: 'success',
            created_at: '2026-05-16T01:00:00Z',
          },
        ],
        count: 1,
      })
      .mockResolvedValueOnce({
        events: [
          {
            id: 'audit-2',
            action: 'auth.service_account.create',
            actor_type: 'dev_mode',
            actor_subject: 'dev-mode',
            actor_display_name: 'Development Mode',
            resource_type: 'service_account',
            resource_id: 'svc-2',
            status: 'success',
            created_at: '2026-05-16T02:00:00Z',
          },
        ],
        count: 1,
      })

    const onNavigate = vi.fn()
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} authStatus={{ enabled: false, mode: 'dev', authenticated: false }} onNavigate={onNavigate} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Authentication')
    expect(generalSection.textContent).toContain('Development Bypass')

    await selectGeneralSubnav(generalSection, 'Governance')
    expect(findSettingsSubnavButton(generalSection, 'Schedule defaults')?.getAttribute('aria-selected')).toBe('true')

    await selectSettingsSubnav(generalSection, 'Service account APIs')
    expect(generalSection.textContent).toContain('Built-in role matrix')
    expect(generalSection.textContent).toContain('Development bypass is active:')
    expect(generalSection.textContent).toContain('Role permissions preview')
    expect(generalSection.querySelector('#settings-governance-panel-service-account-apis')?.hasAttribute('hidden')).toBe(false)

    const openAccessButton = findButton('Manage service accounts')
    expect(openAccessButton).toBeTruthy()
    if (!openAccessButton) return

    await act(async () => {
      openAccessButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onNavigate).toHaveBeenCalledWith('access')
    expect(apiMock.createAuthServiceAccount).not.toHaveBeenCalled()
    expect(apiMock.rotateAuthServiceAccount).not.toHaveBeenCalled()

    await selectSettingsSubnav(generalSection, 'Governance audit')
    const auditPanel = generalSection.querySelector('#settings-governance-panel-recent-audit-events')
    expect(auditPanel?.hasAttribute('hidden')).toBe(false)
    expect(auditPanel?.textContent).toContain('Governance audit')
    expect(auditPanel?.textContent).toContain('system.settings.update')

    const actionInput = auditPanel?.querySelector<HTMLInputElement>('input[name="action"]')
    const actorTypeSelect = auditPanel?.querySelector<HTMLSelectElement>('select[name="actor_type"]')
    const statusSelect = auditPanel?.querySelector<HTMLSelectElement>('select[name="status"]')
    expect(actionInput).toBeTruthy()
    expect(actorTypeSelect).toBeTruthy()
    expect(statusSelect).toBeTruthy()
    if (!actionInput || !actorTypeSelect || !statusSelect) return
    const callsBeforeEdit = apiMock.listAuthAuditEvents.mock.calls.length
    await setFieldValue(actionInput, 'auth.service_account.rotate')
    await setFieldValue(actorTypeSelect, 'dev_mode')
    await setFieldValue(statusSelect, 'success')
    await flushPromises()
    expect(apiMock.listAuthAuditEvents).toHaveBeenCalledTimes(callsBeforeEdit)

    const applyFiltersButton = Array.from(auditPanel?.querySelectorAll('button') || []).find(button => button.textContent?.trim() === 'Apply filters') as HTMLButtonElement | undefined
    expect(applyFiltersButton).toBeTruthy()
    await act(async () => {
      applyFiltersButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.listAuthAuditEvents).toHaveBeenLastCalledWith(expect.objectContaining({
      limit: 20,
      action: 'auth.service_account.rotate',
      actor_type: 'dev_mode',
      status: 'success',
    }))

    const exportAuditButton = Array.from(auditPanel?.querySelectorAll('button') || []).find(button => button.textContent?.trim() === 'Export matching events CSV') as HTMLButtonElement | undefined
    expect(exportAuditButton).toBeTruthy()
    if (!exportAuditButton) return
    downloadBlobMock.mockResolvedValueOnce('cancelled')
    await act(async () => {
      exportAuditButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.downloadAuthAuditEvents).toHaveBeenCalledWith(expect.objectContaining({
      limit: 1000,
      action: 'auth.service_account.rotate',
      actor_type: 'dev_mode',
      status: 'success',
    }))
    expect(downloadBlobMock).toHaveBeenCalledWith(expect.any(Blob), expect.stringMatching(/^apexload-audit-events-\d{4}-\d{2}-\d{2}\.csv$/))
    expect(generalSection.textContent).not.toContain('Audit export downloaded (up to 1,000 matching events).')

    downloadBlobMock.mockResolvedValueOnce('saved')
    await act(async () => {
      exportAuditButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(generalSection.textContent).toContain('Audit export downloaded (up to 1,000 matching events).')
  })

  it('appends older governance audit events into the same table instead of paging', async () => {
    const auditEvent = (index: number) => ({
      id: `audit-${index}`,
      action: 'system.settings.update',
      actor_type: 'dev_mode',
      actor_subject: 'dev-mode',
      actor_display_name: 'Development Mode',
      resource_type: 'system_settings',
      resource_id: `setting-${index}`,
      status: 'success',
      created_at: new Date(Date.UTC(2026, 4, 16, 0, 59 - index)).toISOString(),
    })
    const firstBatch = Array.from({ length: 20 }, (_, index) => auditEvent(index))
    apiMock.listAuthAuditEvents
      .mockResolvedValueOnce({ events: firstBatch, count: 20 })
      // An event recorded since the first load shifts the window by one row.
      .mockResolvedValueOnce({ events: [firstBatch[19], auditEvent(20)], count: 2 })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} authStatus={{ enabled: false, mode: 'dev', authenticated: false }} onNavigate={vi.fn()} />)
    })
    // Audit history loads once effective access confirms view_audit.
    await flushPromises()
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    await selectGeneralSubnav(generalSection, 'Governance')
    await selectSettingsSubnav(generalSection, 'Governance audit')
    const auditPanel = generalSection.querySelector('#settings-governance-panel-recent-audit-events')
    const rows = () => auditPanel?.querySelectorAll('.access-table-wrap tbody tr').length
    expect(rows()).toBe(20)
    expect(Array.from(auditPanel?.querySelectorAll('button') || []).map(button => button.textContent)).not.toContain('Next audit page')

    const scrollWrap = auditPanel?.querySelector('.access-table-wrap') as HTMLDivElement | null
    expect(scrollWrap).toBeTruthy()
    expect(auditPanel?.querySelector('.access-load-older')?.textContent).toBe('Showing 20 matching events · scroll for older')
    if (!scrollWrap) return
    Object.defineProperty(scrollWrap, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollWrap, 'clientHeight', { configurable: true, value: 200 })
    scrollWrap.scrollTop = 900
    await act(async () => {
      scrollWrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.listAuthAuditEvents).toHaveBeenLastCalledWith(expect.objectContaining({ limit: 20, offset: 20 }))
    expect(rows()).toBe(21)
    expect(auditPanel?.querySelector('.access-load-older')?.textContent).toBe('All 21 matching events loaded')
  })

  it('shows the current authenticated identity and effective roles when trusted-header auth is enabled', async () => {
    apiMock.getSystemSettings.mockResolvedValueOnce({
      general: {
        api_endpoint: ':8080',
        max_concurrent_tests: 10,
        metrics_interval_seconds: 1,
      },
      thresholds: {},
      capacity_planning: {
        headroom_pct: 20,
        generator: {
          cpu_cores: 4,
          memory_mb: 8192,
          network_mbps: 1000,
          max_vusers: 10000,
        },
        availability: {
          source: 'configured',
          configured_available_generators: 1,
        },
      },
      notifications: { webhooks: [] },
      auth: {
        mode: 'trusted_headers',
        provider_name: 'Microsoft Entra ID',
        login_url: 'https://login.example.test/start',
        logout_url: '',
        user_header: 'X-Auth-Request-User',
        name_header: 'X-Auth-Request-Name',
        email_header: 'X-Auth-Request-Email',
        roles_header: 'X-APEXLoad-Roles',
        project_roles_header: 'X-APEXLoad-Project-Roles',
      },
    })
    apiMock.getAuthDiagnostics.mockResolvedValueOnce({
      enabled: true,
      mode: 'trusted_headers',
      provider_name: 'Microsoft Entra ID',
      provider_model: 'upstream_gateway',
      ready: true,
      summary: 'Auth mode is ready with 1 advisory check(s) still worth reviewing.',
      checks: [
        { id: 'subject_header', label: 'Subject Header', status: 'pass', summary: 'Configured', detail: 'X-Auth-Request-User' },
        { id: 'role_headers', label: 'Role Header Mapping', status: 'pass', summary: 'Configured', detail: 'X-APEXLoad-Roles | X-APEXLoad-Project-Roles' },
        { id: 'current_request_identity', label: 'Current Request Identity', status: 'pass', summary: 'Trusted headers authenticated the current request.', detail: 'alice-admin' },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(root,
        <SettingsPage
          theme="dark"
          onThemeChange={vi.fn()}
          authStatus={{
            enabled: true,
            mode: 'trusted_headers',
            authenticated: true,
            user: {
              subject: 'alice-admin',
              display_name: 'Alice Admin',
              email: 'alice@example.com',
              global_roles: ['system_admin', 'viewer'],
              project_roles: {
                'project-1': ['editor', 'viewer'],
                'project-2': ['project_admin'],
              },
            },
          }}
        />,
      )
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Authentication')

    const authModeSelect = findSettingSelect(generalSection, 'Access Control Mode')
    expect(authModeSelect).toBeTruthy()
    if (!authModeSelect) return

    await setFieldValue(authModeSelect, 'trusted_headers')

    expect(generalSection.textContent).toContain('Current Session Access')
    expect(generalSection.textContent).toContain('Authenticated')
    expect(generalSection.textContent).toContain('alice-admin')
    expect(generalSection.textContent).toContain('Alice Admin')
    expect(generalSection.textContent).toContain('Microsoft Entra ID Gateway Contract')
    expect(generalSection.textContent).toContain('Required Subject Header')
    expect(generalSection.textContent).toContain('X-Auth-Request-User')
    expect(generalSection.textContent).toContain('Global Role Mapping')
    expect(generalSection.textContent).toContain('X-APEXLoad-Roles')
    expect(generalSection.textContent).toContain('Microsoft Entra ID Troubleshooting')
    expect(generalSection.textContent).toContain('Headers detected')
    expect(generalSection.textContent).toContain('Auth Diagnostics')
    expect(generalSection.textContent).toContain('Auth mode is ready with 1 advisory check(s) still worth reviewing.')
    expect(generalSection.textContent).toContain('Current Request Identity')
    expect(generalSection.textContent).toContain('Pass | alice-admin')

    const viewRolesBtn = findButton('View session roles & effective access')
    expect(viewRolesBtn).toBeTruthy()
    await act(async () => { viewRolesBtn?.click() })
    await flushPromises()
    expect(generalSection.querySelector('#settings-governance-panel-service-account-apis')?.hasAttribute('hidden')).toBe(false)
    expect(generalSection.textContent).toContain('Built-in role matrix')
    expect(generalSection.textContent).toContain('Current session effective access')
    expect(generalSection.textContent).toContain('alice@example.com')
    expect(generalSection.textContent).toContain('System Admin, Viewer')
    expect(generalSection.textContent).toContain('Customer Portal (project-1): Editor, Viewer')
    expect(generalSection.textContent).toContain('project-2: Project Admin')
    expect(generalSection.textContent).toContain('System Configuration')
    expect(generalSection.textContent).toContain('Update system settings')
    expect(generalSection.textContent).toContain('Tests and Scenarios')
    expect(generalSection.textContent).toContain('Allowed via project role')
  })

  it('renders OIDC diagnostics from the backend readiness payload', async () => {
    apiMock.getSystemSettings.mockResolvedValueOnce({
      general: {
        api_endpoint: ':8080',
        max_concurrent_tests: 10,
        metrics_interval_seconds: 1,
      },
      thresholds: {},
      capacity_planning: {
        headroom_pct: 20,
        generator: {
          cpu_cores: 4,
          memory_mb: 8192,
          network_mbps: 1000,
          max_vusers: 10000,
        },
        availability: {
          source: 'configured',
          configured_available_generators: 1,
        },
      },
      notifications: { webhooks: [] },
      auth: {
        mode: 'oidc',
        provider_name: 'Example OIDC',
        issuer_url: 'https://login.example.test/tenant/v2.0',
        client_id: 'apexload-dashboard',
        client_secret_env_var: 'APEXLOAD_OIDC_CLIENT_SECRET',
        redirect_url: 'https://apexload.example.test/api/v1/auth/callback',
        scopes: ['openid', 'profile', 'email'],
        roles_claim: 'roles',
        project_roles_claim: 'project_roles',
        session_secret_env_var: 'APEXLOAD_AUTH_SESSION_SECRET',
        logout_url: '/',
        login_url: '',
        user_header: 'X-Auth-Request-User',
        name_header: 'X-Auth-Request-Name',
        email_header: 'X-Auth-Request-Email',
        roles_header: 'X-APEXLoad-Roles',
        project_roles_header: 'X-APEXLoad-Project-Roles',
      },
    })
    apiMock.getAuthDiagnostics.mockResolvedValueOnce({
      enabled: true,
      mode: 'oidc',
      provider_name: 'Example OIDC',
      provider_model: 'native_oidc',
      ready: false,
      summary: 'Auth mode is not ready yet. Resolve 2 failing check(s) before relying on this configuration.',
      checks: [
        { id: 'client_secret_env', label: 'Client Secret Environment Variable', status: 'fail', summary: 'Environment variable is not set on the controller.', detail: 'APEXLOAD_OIDC_CLIENT_SECRET' },
        { id: 'issuer_discovery', label: 'OIDC Discovery', status: 'fail', summary: 'APEX Load could not reach the issuer discovery document.', detail: 'dial tcp: lookup login.example.test: no such host' },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Authentication')

    expect(generalSection.textContent).toContain('Native OIDC Session Flow')
    expect(generalSection.textContent).toContain('Auth Diagnostics')
    expect(generalSection.textContent).toContain('Needs attention')
    expect(generalSection.textContent).toContain('Auth mode is not ready yet. Resolve 2 failing check(s) before relying on this configuration.')
    expect(generalSection.textContent).toContain('Client Secret Environment Variable')
    expect(generalSection.textContent).toContain('Action Required | APEXLOAD_OIDC_CLIENT_SECRET')
    expect(generalSection.textContent).toContain('OIDC Discovery')
  })

  it('saves notification webhook settings through system settings', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    await selectTopLevelSettingsTab('Integrations')
    const integrationsSection = container.querySelector('#settings-section-integrations')
    expect(integrationsSection).toBeTruthy()
    if (!integrationsSection) return

    await selectSettingsSubnav(integrationsSection, 'Notifications')
    const addWebhookButton = findButton('Add Webhook')
    expect(addWebhookButton).toBeTruthy()
    if (!addWebhookButton) return

    await act(async () => {
      addWebhookButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const webhookCard = integrationsSection.querySelector('.settings-notification-webhook-card')
    expect(webhookCard).toBeTruthy()
    if (!webhookCard) return

    const nameInput = webhookCard.querySelector('input[placeholder="Perf Alerts"]') as HTMLInputElement | null
    const urlInput = webhookCard.querySelector('input[placeholder="https://hooks.slack.com/services/..."]') as HTMLInputElement | null
    const formatSelect = webhookCard.querySelector('select') as HTMLSelectElement | null
    expect(nameInput).toBeTruthy()
    expect(urlInput).toBeTruthy()
    expect(formatSelect).toBeTruthy()
    if (!nameInput || !urlInput || !formatSelect) return

    await setFieldValue(nameInput, 'Slack Alerts Updated')
    await setFieldValue(urlInput, 'https://hooks.slack.test/services/T000/B000/abc123')
    await setFieldValue(formatSelect, 'slack')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      notifications: {
        webhooks: [expect.objectContaining({
          name: 'Slack Alerts Updated',
          enabled: true,
          url: 'https://hooks.slack.test/services/T000/B000/abc123',
          format: 'slack',
        })],
      },
    }))
    expect(container.textContent).toContain('Settings saved.')
  })

  it('persists selected notification webhook event filters', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)
    const baseline = await apiMock.getSystemSettings()
    const webhook = {
      name: 'Slack Alerts',
      enabled: true,
      url: 'https://hooks.slack.test/services/T000/B000/abc123',
      format: 'slack' as const,
      events: ['test_created', 'test_failed'],
      api_token: '',
      entity_selector: '',
    }
    apiMock.getSystemSettings.mockResolvedValue({
      ...baseline,
      notifications: {
        webhooks: [webhook],
      },
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    await selectTopLevelSettingsTab('Integrations')
    const integrationsSection = container.querySelector('#settings-section-integrations')
    expect(integrationsSection).toBeTruthy()
    if (!integrationsSection) return

    await selectSettingsSubnav(integrationsSection, 'Notifications')

    const webhookCard = integrationsSection.querySelector('.settings-notification-webhook-card')
    expect(webhookCard).toBeTruthy()
    if (!webhookCard) return

    const testCreatedCheckbox = webhookCard.querySelector<HTMLInputElement>('input[data-testid="notification-webhook-0-event-test_created"]')
    const testFailedCheckbox = webhookCard.querySelector<HTMLInputElement>('input[data-testid="notification-webhook-0-event-test_failed"]')
    expect(testCreatedCheckbox).toBeTruthy()
    expect(testFailedCheckbox).toBeTruthy()
    expect(testCreatedCheckbox?.disabled).toBe(false)
    expect(testFailedCheckbox?.disabled).toBe(false)
    if (!testCreatedCheckbox || !testFailedCheckbox) return

    const nameInput = webhookCard.querySelector('input[placeholder="Perf Alerts"]') as HTMLInputElement | null
    const urlInput = webhookCard.querySelector('input[placeholder="https://hooks.slack.com/services/..."]') as HTMLInputElement | null
    const formatSelect = webhookCard.querySelector('select') as HTMLSelectElement | null
    expect(nameInput).toBeTruthy()
    expect(urlInput).toBeTruthy()
    expect(formatSelect).toBeTruthy()
    if (!nameInput || !urlInput || !formatSelect) return

    expect(testCreatedCheckbox.checked).toBe(true)
    expect(testFailedCheckbox.checked).toBe(true)
    await setFieldValue(nameInput, 'Slack Alerts Updated')
    expect(nameInput.value).toBe('Slack Alerts Updated')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      notifications: {
        webhooks: [expect.objectContaining({
          events: ['test_created', 'test_failed'],
        })],
      },
    }))
  })

  it('lets a webhook subscribe to aborted runs (HA-18)', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)
    const baseline = await apiMock.getSystemSettings()
    apiMock.getSystemSettings.mockResolvedValue({
      ...baseline,
      notifications: {
        webhooks: [{
          name: 'Run outcomes',
          enabled: true,
          url: 'https://hooks.slack.test/services/T000/B000/abc123',
          format: 'slack' as const,
          events: ['test_complete', 'test_failed'],
          api_token: '',
          entity_selector: '',
        }],
      },
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Integrations')
    const integrationsSection = container.querySelector('#settings-section-integrations')
    if (!integrationsSection) throw new Error('integrations section missing')
    await selectSettingsSubnav(integrationsSection, 'Notifications')
    const webhookCard = integrationsSection.querySelector('.settings-notification-webhook-card')
    const abortedCheckbox = webhookCard?.querySelector<HTMLInputElement>('input[data-testid="notification-webhook-0-event-test_aborted"]')
    if (!abortedCheckbox) throw new Error('test_aborted is not a selectable event')
    expect(abortedCheckbox.closest('label')?.textContent).toContain('Test Aborted')
    expect(abortedCheckbox.checked).toBe(false)
    expect(abortedCheckbox.disabled).toBe(false)

    await act(async () => {
      abortedCheckbox.click()
    })
    const saveButton = findButton('Save pending settings')
    if (!saveButton) throw new Error('save button missing')
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      notifications: {
        webhooks: [expect.objectContaining({
          events: expect.arrayContaining(['test_complete', 'test_failed', 'test_aborted']),
        })],
      },
    }))
  })

  it('saves Dynatrace notification metadata through system settings', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    await selectTopLevelSettingsTab('Integrations')
    const integrationsSection = container.querySelector('#settings-section-integrations')
    expect(integrationsSection).toBeTruthy()
    if (!integrationsSection) return

    await selectSettingsSubnav(integrationsSection, 'Notifications')
    const addWebhookButton = findButton('Add Webhook')
    expect(addWebhookButton).toBeTruthy()
    if (!addWebhookButton) return

    await act(async () => {
      addWebhookButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    let webhookCard = integrationsSection?.querySelector('.settings-notification-webhook-card')
    expect(webhookCard).toBeTruthy()
    if (!webhookCard) return

    const formatSelect = webhookCard.querySelector('select') as HTMLSelectElement | null
    expect(formatSelect).toBeTruthy()
    if (!formatSelect) return

    await setFieldValue(formatSelect, 'dynatrace')
    await flushPromises()

    webhookCard = container.querySelector('#settings-section-integrations .settings-notification-webhook-card')
    expect(webhookCard).toBeTruthy()
    if (!webhookCard) return

    const urlInput = webhookCard.querySelector('input[placeholder="https://{environment}.live.dynatrace.com/api/v2/events/ingest"]') as HTMLInputElement | null
    let tokenInput = webhookCard.querySelector('input[placeholder="dt0c01..."]') as HTMLInputElement | null
    let timeoutInput = webhookCard.querySelector('input[placeholder="15"]') as HTMLInputElement | null
    let entityInput = webhookCard.querySelector('input[placeholder="type(SERVICE),entityName.equals(CheckoutService)"]') as HTMLInputElement | null
    expect(urlInput).toBeTruthy()
    expect(tokenInput).toBeTruthy()
    expect(timeoutInput).toBeTruthy()
    expect(entityInput).toBeTruthy()
    if (!urlInput || !tokenInput || !timeoutInput || !entityInput) return

    await setFieldValue(urlInput, 'https://example.live.dynatrace.com/api/v2/events/ingest')
    await flushPromises()
    tokenInput = container.querySelector('#settings-section-integrations input[placeholder="dt0c01..."]') as HTMLInputElement | null
    timeoutInput = container.querySelector('#settings-section-integrations input[placeholder="15"]') as HTMLInputElement | null
    entityInput = container.querySelector('#settings-section-integrations input[placeholder="type(SERVICE),entityName.equals(CheckoutService)"]') as HTMLInputElement | null
    expect(tokenInput).toBeTruthy()
    expect(timeoutInput).toBeTruthy()
    expect(entityInput).toBeTruthy()
    if (!tokenInput || !timeoutInput || !entityInput) return
    await setFieldValue(tokenInput, 'dt-token')
    await flushPromises()
    timeoutInput = container.querySelector('#settings-section-integrations input[placeholder="15"]') as HTMLInputElement | null
    entityInput = container.querySelector('#settings-section-integrations input[placeholder="type(SERVICE),entityName.equals(CheckoutService)"]') as HTMLInputElement | null
    expect(timeoutInput).toBeTruthy()
    expect(entityInput).toBeTruthy()
    if (!timeoutInput || !entityInput) return
    await setFieldValue(timeoutInput, '30')
    await flushPromises()
    entityInput = container.querySelector('#settings-section-integrations input[placeholder="type(SERVICE),entityName.equals(CheckoutService)"]') as HTMLInputElement | null
    expect(entityInput).toBeTruthy()
    if (!entityInput) return
    await setFieldValue(entityInput, 'type(SERVICE),entityName.equals(CheckoutService)')
    await flushPromises()

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      notifications: {
        webhooks: [expect.objectContaining({
          enabled: true,
          url: 'https://example.live.dynatrace.com/api/v2/events/ingest',
          format: 'dynatrace',
          api_token: 'dt-token',
          timeout_minutes: 30,
          entity_selector: 'type(SERVICE),entityName.equals(CheckoutService)',
        })],
      },
    }))
    expect(container.textContent).toContain('Settings saved.')
  })

  it('keeps the write-only Dynatrace token marker when only the display name changes', async () => {
    const baseline = await apiMock.getSystemSettings()
    apiMock.getSystemSettings.mockResolvedValueOnce({
      ...baseline,
      notifications: {
        webhooks: [{
          name: 'Old Dynatrace name',
          enabled: true,
          url: 'https://example.live.dynatrace.com/api/v2/events/ingest',
          format: 'dynatrace',
          events: ['telemetry_breached'],
          api_token: '',
          has_api_token: true,
          timeout_minutes: 15,
        }],
      },
    })
    apiMock.updateSystemSettings.mockImplementation(async (settings) => settings)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Integrations')
    const integrationsSection = container.querySelector('#settings-section-integrations')
    expect(integrationsSection).toBeTruthy()
    if (!integrationsSection) return
    await selectSettingsSubnav(integrationsSection, 'Notifications')

    const webhookCard = integrationsSection.querySelector('.settings-notification-webhook-card')
    const nameInput = webhookCard?.querySelector('input[placeholder="Perf Alerts"]') as HTMLInputElement | null
    const tokenInput = webhookCard?.querySelector('input[placeholder="Configured; enter a new token to rotate"]') as HTMLInputElement | null
    expect(nameInput).toBeTruthy()
    expect(tokenInput).toBeTruthy()
    if (!nameInput || !tokenInput) return
    expect(tokenInput.value).toBe('')

    await setFieldValue(nameInput, 'Renamed Dynatrace')
    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      notifications: {
        webhooks: [expect.objectContaining({
          name: 'Renamed Dynatrace',
          format: 'dynatrace',
          url: 'https://example.live.dynatrace.com/api/v2/events/ingest',
          api_token: '',
          has_api_token: true,
        })],
      },
    }))
  })

  it('validates trusted-header auth when no roles headers are configured', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return

    await selectGeneralSubnav(generalSection, 'Authentication')

    const authModeSelect = findSettingSelect(generalSection, 'Access Control Mode')
    expect(authModeSelect).toBeTruthy()
    if (!authModeSelect) return

    await setFieldValue(authModeSelect, 'trusted_headers')

    const authInputs = Array.from(generalSection.querySelectorAll('input')).filter(input => {
      const element = input as HTMLInputElement
      return element.placeholder === 'X-APEXLoad-Roles' || element.placeholder === 'X-APEXLoad-Project-Roles'
    }) as HTMLInputElement[]
    expect(authInputs).toHaveLength(2)
    if (authInputs.length !== 2) return

    await setFieldValue(authInputs[0], '')
    await setFieldValue(authInputs[1], '')

    expect(container.textContent).toContain('Trusted header auth requires a roles header or project roles header.')
    const saveButton = findButton('Save pending settings')
    expect(saveButton?.disabled).toBe(true)
  })

  it('names confirmation dialogs, moves focus inside, and closes with Escape', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const resetButton = findButton('Reset All Settings to Defaults')
    expect(resetButton).toBeTruthy()
    if (!resetButton) return
    resetButton.focus()

    await act(async () => {
      resetButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    const dialog = container.querySelector<HTMLElement>('[role="dialog"]')
    expect(dialog).toBeTruthy()
    expect(dialog?.getAttribute('aria-labelledby')).toBeTruthy()
    expect(document.activeElement?.textContent).toBe('Cancel')
    expect(dialog?.querySelector('button[aria-label="Close dialog"]')).toBeTruthy()

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(document.activeElement).toBe(resetButton)
  })

  it('shows a threshold validation error inline under its field and badges the Thresholds chip', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdsSection).toBeTruthy()
    if (!thresholdsSection) return

    const p99Input = findSettingInput(thresholdsSection, 'Max Response Time (P99 ms)')
    expect(p99Input).toBeTruthy()
    if (!p99Input) return
    await setFieldValue(p99Input, '-5')

    const fieldErrors = Array.from(thresholdsSection.querySelectorAll('.settings-field-error')).map(el => el.textContent)
    expect(fieldErrors).toContain('Max P99 latency must be greater than 0 ms.')

    const topbar = document.querySelector('[data-testid="settings-topbar"]')
    // With a badge showing, the chip's aria-label folds in the issue count so
    // assistive tech announces it.
    expect(topbar).toBeTruthy()
    // Only the destination that owns the bad field is marked, with a count.
    const marked = Array.from(container.querySelectorAll('nav[aria-label="Settings sections"] .settings-nav-issue-count'))
    expect(marked.map(badge => badge.parentElement?.textContent?.replace(badge.textContent || '', ''))).toEqual(['Alert & stop policies'])
    expect(marked[0]?.getAttribute('aria-label')).toBe('1 validation issue')
  })

  it('summarizes validation errors from other sections with a jump control', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdsSection).toBeTruthy()
    if (!thresholdsSection) return
    const p99Input = findSettingInput(thresholdsSection, 'Max Response Time (P99 ms)')
    expect(p99Input).toBeTruthy()
    if (!p99Input) return
    await setFieldValue(p99Input, '-5')

    await selectTopLevelSettingsTab('General')
    const errorsBlock = container.querySelector('.settings-errors')
    expect(errorsBlock?.textContent).toContain('1 issue in Alert & stop policies')

    const reviewButton = Array.from(errorsBlock?.querySelectorAll('button') ?? []).find(button => button.textContent === 'Review')
    expect(reviewButton).toBeTruthy()
    if (!reviewButton) return
    await act(async () => {
      reviewButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('#settings-section-thresholds')?.hasAttribute('hidden')).toBe(false)
  })

  it('badges the capacity subnav tab that owns a validation error', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    await selectSettingsSubnav(capacitySection, 'Generator profile')
    const cpuInput = findSettingInput(capacitySection, 'Generator CPU (cores)')
    expect(cpuInput).toBeTruthy()
    if (!cpuInput) return
    await setFieldValue(cpuInput, '0')

    const generatorTab = findSettingsSubnavButton(capacitySection, 'Generator profile')
    expect(generatorTab?.querySelector('.settings-subnav-badge')?.textContent).toBe('1')
    expect(capacitySection.textContent).toContain('Generator CPU cores must be greater than 0.')
  })

  it('clearing Configured Available Generators shows a required-field error instead of snapping to 0', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    await selectSettingsSubnav(capacitySection, 'Availability')
    const configuredInput = findSettingInput(capacitySection, 'Configured Available Generators')
    expect(configuredInput).toBeTruthy()
    if (!configuredInput) return

    await setFieldValue(configuredInput, '')
    expect(configuredInput.value).toBe('')
    expect(capacitySection.textContent).toContain('Configured available generators is required.')

    const saveButton = findButton('Save pending settings')
    expect(saveButton?.disabled).toBe(true)
    expect(findButton('Discard Changes')).toBeTruthy()
    expect(findButton('No pending settings')).toBeFalsy()
  })

  it('registers a blank capacity draft as dirty until it is discarded', async () => {
    const registered: Array<{ guard: NavigationGuard; dirty: boolean }> = []
    const registrar = (guard: NavigationGuard, dirty: boolean) => {
      registered.push({ guard, dirty })
      return () => {}
    }

    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={registrar}>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    await selectSettingsSubnav(capacitySection, 'Availability')
    const configuredInput = findSettingInput(capacitySection, 'Configured Available Generators')
    expect(configuredInput).toBeTruthy()
    if (!configuredInput) return
    await setFieldValue(configuredInput, '')

    const latest = registered.filter(entry => entry.guard.id === 'system-settings').pop()
    expect(latest?.dirty).toBe(true)
    expect(latest?.guard.isDirty()).toBe(true)
    expect(findButton('Save pending settings')?.disabled).toBe(true)
    expect(findButton('Discard Changes')).toBeTruthy()

    await act(async () => {
      latest?.guard.discard()
    })
    expect(latest?.guard.isDirty()).toBe(false)
    expect(configuredInput.value).toBe('1')
  })

  it('discarding changes clears capacity field drafts', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    await selectSettingsSubnav(capacitySection, 'Availability')
    const configuredInput = findSettingInput(capacitySection, 'Configured Available Generators')
    expect(configuredInput).toBeTruthy()
    if (!configuredInput) return

    await setFieldValue(configuredInput, '4')
    expect(configuredInput.value).toBe('4')

    const discardButton = findButton('Discard Changes')
    expect(discardButton).toBeTruthy()
    if (!discardButton) return
    await act(async () => {
      discardButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    // Live pod capacity is only applied through the explicit preset action.
    expect(configuredInput.value).toBe('1')
  })

  it('disables threshold and capacity inputs for sessions without manage_system but keeps subnav browsable', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: [{
        id: 'system_configuration',
        name: 'System Configuration',
        description: '',
        operations: [
          { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
          { id: 'manage_system', label: 'Update system settings', allowed: false },
        ],
      }],
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdsSection).toBeTruthy()
    if (!thresholdsSection) return
    const errorRateInput = findSettingInput(thresholdsSection, 'Max Error Rate (%)')
    // Fieldset-inherited disabling: the input's own attribute stays false, so
    // assert on the wrapping fieldset.
    expect(errorRateInput?.closest('fieldset')?.disabled).toBe(true)

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    await selectSettingsSubnav(capacitySection, 'Generator profile')
    const cpuInput = findSettingInput(capacitySection, 'Generator CPU (cores)')
    expect(cpuInput?.closest('fieldset')?.disabled).toBe(true)
  })

  it('fails closed immediately while effective access for a new scope is loading', async () => {
    let resolveSecondScope: ((value: {
      enabled: boolean
      authenticated: boolean
      resources: DashboardAuthEffectiveAccessResource[]
    }) => void) | undefined
    apiMock.getAuthEffectiveAccess.mockImplementation((
      _projectId?: string,
      options?: { application_repository_id?: string },
    ) => {
      if (options?.application_repository_id === 'repo-2') {
        return new Promise(resolve => {
          resolveSecondScope = resolve
        })
      }
      return Promise.resolve({
        enabled: true,
        authenticated: true,
        resources: [{
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [{ id: 'manage_system', label: 'Update system settings', allowed: true }],
        }],
      })
    })
    const firstRepository = {
      id: 'repo-1', domain_id: 'domain-1', name: 'Repository', created_at: '', updated_at: '',
    }
    const secondRepository = { ...firstRepository, id: 'repo-2' }

    await act(async () => {
      renderWithSettingsTopbar(root, (
        <SettingsPage theme="dark" onThemeChange={vi.fn()} applicationRepository={firstRepository} />
      ))
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Performance thresholds')
    let errorRateInput = findSettingInput(container, 'Max Error Rate (%)')
    expect(errorRateInput?.closest('fieldset')?.disabled).toBe(false)
    expect(errorRateInput).toBeTruthy()
    if (!errorRateInput) return
    await setFieldValue(errorRateInput, '5')
    expect(findButton('Save pending settings')?.disabled).toBe(false)
    expect(findButton('Reset All Settings to Defaults')?.disabled).toBe(false)

    await act(async () => {
      renderWithSettingsTopbar(root, (
        <SettingsPage theme="dark" onThemeChange={vi.fn()} applicationRepository={secondRepository} />
      ))
    })

    errorRateInput = findSettingInput(container, 'Max Error Rate (%)')
    expect(errorRateInput?.closest('fieldset')?.disabled).toBe(true)
    expect(findButton('Save pending settings')?.disabled).toBe(true)
    expect(findButton('Reset All Settings to Defaults')?.disabled).toBe(true)
    expect(apiMock.updateSystemSettings).not.toHaveBeenCalled()

    await act(async () => {
      resolveSecondScope?.({ enabled: true, authenticated: true, resources: [] })
      await Promise.resolve()
    })
  })

  it('keeps the form disabled and offers Retry when settings fail to load', async () => {
    apiMock.getSystemSettings.mockRejectedValueOnce(new Error('boom'))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const retryButton = findButton('Retry Loading Settings')
    expect(retryButton).toBeTruthy()
    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdsSection).toBeTruthy()
    if (!thresholdsSection) return
    const errorRateInput = findSettingInput(thresholdsSection, 'Max Error Rate (%)')
    expect(errorRateInput?.closest('fieldset')?.disabled).toBe(true)

    if (!retryButton) return
    await act(async () => {
      retryButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(findButton('Retry Loading Settings')).toBeUndefined()
    expect(errorRateInput?.closest('fieldset')?.disabled).toBe(false)
  })

  it('ignores an older settings load after the API client changes', async () => {
    const baseline = await apiMock.getSystemSettings()
    let resolveOlder: ((value: typeof baseline) => void) | undefined
    apiMock.getSystemSettings.mockImplementationOnce(() => new Promise<typeof baseline>(resolve => {
      resolveOlder = resolve
    }))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })

    apiProviderState.current = {
      ...apiMock,
      getSystemSettings: vi.fn().mockResolvedValue({
        ...baseline,
        general: {
          ...baseline.general,
          api_endpoint: ':9090',
          max_concurrent_tests: 22,
          metrics_interval_seconds: 2,
          usage_snapshot_interval_seconds: 120,
        },
      }),
    }
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await act(async () => {
      resolveOlder?.({
        ...baseline,
        general: {
          ...baseline.general,
          api_endpoint: ':7070',
          max_concurrent_tests: 7,
          metrics_interval_seconds: 7,
          usage_snapshot_interval_seconds: 700,
        },
      })
    })
    await flushPromises()

    const maxConcurrent = findSettingInput(
      container.querySelector('#settings-section-general') ?? container,
      'Max Concurrent Tests',
    )
    expect(maxConcurrent?.value).toBe('22')
  })

  it('registers a dirty navigation guard for unsaved settings edits', async () => {
    const registered: Array<{ guard: NavigationGuard; dirty: boolean }> = []
    const registrar = (guard: NavigationGuard, dirty: boolean) => {
      registered.push({ guard, dirty })
      return () => {}
    }

    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={registrar}>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flushPromises()

    const settingsGuards = registered.filter(entry => entry.guard.id === 'system-settings')
    expect(settingsGuards.length).toBeGreaterThan(0)
    expect(settingsGuards[settingsGuards.length - 1].guard.isDirty()).toBe(false)

    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdsSection).toBeTruthy()
    if (!thresholdsSection) return
    const p99Input = findSettingInput(thresholdsSection, 'Max Response Time (P99 ms)')
    expect(p99Input).toBeTruthy()
    if (!p99Input) return
    await setFieldValue(p99Input, '1500')

    const latest = registered.filter(entry => entry.guard.id === 'system-settings').pop()
    expect(latest?.dirty).toBe(true)
    expect(latest?.guard.isDirty()).toBe(true)

    await act(async () => {
      latest?.guard.discard()
    })
    expect(latest?.guard.isDirty()).toBe(false)
  })

  it('includes domain drafts in the page navigation guard and discards them to the saved value', async () => {
    const registered: Array<{ guard: NavigationGuard; dirty: boolean }> = []
    const registrar = (guard: NavigationGuard, dirty: boolean) => {
      registered.push({ guard, dirty })
      return () => {}
    }

    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={registrar}>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPageDomainHarness />
          </TopbarContributionProvider>
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    const selectedRow = Array.from(domainSection?.querySelectorAll('.setting-row') || []).find(row => row.textContent?.includes('Selected Domain'))
    const nameInput = selectedRow?.querySelector('input') as HTMLInputElement | null
    expect(nameInput).toBeTruthy()
    if (!nameInput) return

    await setFieldValue(nameInput, 'Unsaved Default Domain')
    const latest = registered.filter(entry => entry.guard.id === 'system-settings').pop()
    expect(latest?.dirty).toBe(true)
    expect(latest?.guard.isDirty()).toBe(true)

    await act(async () => {
      latest?.guard.discard()
    })
    expect(nameInput.value).toBe(defaultDomain.name)
    expect(latest?.guard.isDirty()).toBe(false)
  })

  it('guards creation drafts and commits them to the scope where editing began', async () => {
    const registered: Array<{ guard: NavigationGuard; dirty: boolean }> = []
    const registrar = (guard: NavigationGuard, dirty: boolean) => {
      registered.push({ guard, dirty })
      return () => {}
    }
    const retailDomain: Domain = { id: 'retail', name: 'Retail', created_at: '', updated_at: '' }
    const createdProject = { id: 'project-new', name: 'New Project', domain_id: defaultDomain.id, created_at: '', updated_at: '' }
    applicationContextMock.createAndSelectApplication.mockResolvedValue({
      id: 'app-new',
      project_id: 'project-1',
      name: 'New Application',
      created_at: '',
      updated_at: '',
    })
    projectContextMock.createAndSelectProject.mockResolvedValue(createdProject)
    const renderPage = (activeDomain: Domain) => root.render(
      <NavigationGuardRegisterContext.Provider value={registrar}>
        <TopbarContributionProvider>
          <SettingsTopbarHarness />
          <SettingsPage
            theme="dark"
            onThemeChange={vi.fn()}
            domains={[defaultDomain, retailDomain]}
            activeDomain={activeDomain}
          />
        </TopbarContributionProvider>
      </NavigationGuardRegisterContext.Provider>,
    )

    await act(async () => renderPage(defaultDomain))
    await flushPromises()
    const applicationInput = container.querySelector<HTMLInputElement>('input[placeholder="Create application, e.g. ACC"]')
    const projectInput = container.querySelector<HTMLInputElement>('input[placeholder="Create project, e.g. Customer Portal"]')
    expect(projectInput).toBeTruthy()
    expect(applicationInput).toBeTruthy()
    if (!applicationInput || !projectInput) return
    await setFieldValue(applicationInput, 'New Application')
    await setFieldValue(projectInput, 'New Project')

    let latest = registered.filter(entry => entry.guard.id === 'system-settings').pop()
    expect(latest?.dirty).toBe(true)
    expect(latest?.guard.isDirty()).toBe(true)

    projectContextMock.activeProject = { id: 'project-2', name: 'Retail Project', created_at: '', updated_at: '' }
    await act(async () => renderPage(retailDomain))
    await flushPromises()
    latest = registered.filter(entry => entry.guard.id === 'system-settings').pop()
    await act(async () => {
      expect(await latest?.guard.save()).toBe(true)
    })
    await flushPromises()

    expect(applicationContextMock.createAndSelectApplication).toHaveBeenCalledWith('New Application', 'project-1')
    expect(projectContextMock.createAndSelectProject).toHaveBeenCalledWith({ name: 'New Project', domain_id: defaultDomain.id })
    expect(latest?.guard.isDirty()).toBe(false)
  })

  it('guards a domain switch and applies the pending selection only after discard', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPageDomainHarness />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    expect(domainSection).toBeTruthy()
    if (!domainSection) return
    const retailButton = Array.from(domainSection.querySelectorAll('.settings-app-card')).find(button => button.textContent?.includes('Retail')) as HTMLButtonElement | undefined
    const defaultButton = Array.from(domainSection.querySelectorAll('.settings-app-card')).find(button => button.textContent?.includes(defaultDomain.name)) as HTMLButtonElement | undefined
    expect(retailButton && defaultButton).toBeTruthy()
    expect(defaultButton).toBeTruthy()
    expect(retailButton).toBeTruthy()
    if (!retailButton || !defaultButton) return
    await act(async () => retailButton.click())

    const selectedRow = Array.from(domainSection.querySelectorAll('.setting-row')).find(row => row.textContent?.includes('Selected Domain'))
    const nameInput = selectedRow?.querySelector('input') as HTMLInputElement | null
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await setFieldValue(nameInput, 'Retail draft')
    await act(async () => defaultButton.click())

    expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
    expect(domainSection.querySelector('.settings-app-card.active')?.textContent).toContain('Retail')
    const discard = Array.from(document.querySelectorAll('.unsaved-changes-modal button')).find(button => button.textContent === 'Discard changes') as HTMLButtonElement | undefined
    await act(async () => discard?.click())
    expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
    expect(domainSection.querySelector('.settings-app-card.active')?.textContent).toContain(defaultDomain.name)
    expect(nameInput.value).toBe(defaultDomain.name)
  })

  it('saves a project draft before completing a guarded project switch', async () => {
    const secondProject = {
      id: 'project-2',
      name: 'Payments',
      settings: { redaction_rules: [], max_vusers: 50 },
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    seedProjectCatalog([
        {
          id: 'project-1',
          name: 'Customer Portal',
          settings: { redaction_rules: [], max_vusers: 250 },
          created_at: '2026-05-15T00:00:00Z',
          updated_at: '2026-05-15T00:00:00Z',
        },
        secondProject,
      ])
    projectApiMock.updateProject.mockImplementation(async (id: string, data: { name: string; settings?: ProjectSettings }) => ({
      id,
      name: data.name,
      settings: data.settings,
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-16T00:00:00Z',
    }))

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return
    const nameInput = projectSection.querySelector<HTMLInputElement>('input[aria-label="Edit project name"]')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await setFieldValue(nameInput, 'Customer Portal Renamed')

    const paymentsButton = Array.from(projectSection.querySelectorAll('.settings-app-card')).find(button => button.textContent?.includes('Payments')) as HTMLButtonElement | undefined
    await act(async () => paymentsButton?.click())
    expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
    const save = Array.from(document.querySelectorAll('.unsaved-changes-modal button')).find(button => button.textContent === 'Save changes') as HTMLButtonElement | undefined
    await act(async () => save?.click())
    await flushPromises()

    expect(projectApiMock.updateProject).toHaveBeenCalledWith('project-1', expect.objectContaining({ name: 'Customer Portal Renamed' }))
    expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
    expect(projectSection.querySelector('.settings-app-card.active')?.textContent).toContain('Payments')
    // The catalog cursor and the workspace project are one selection: every
    // other surface reads the context, not this tab's local highlight.
    expect(projectContextMock.setActiveProject).toHaveBeenCalledWith(expect.objectContaining({ id: 'project-2' }))
  })

  it('promotes a project card click to the workspace project scope', async () => {
    seedProjectCatalog([
      { id: 'project-1', name: 'Customer Portal', created_at: '', updated_at: '' },
      { id: 'project-2', name: 'Payments', created_at: '', updated_at: '' },
    ])

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return

    const payments = Array.from(projectSection.querySelectorAll('.settings-app-card'))
      .find(button => button.textContent?.includes('Payments')) as HTMLButtonElement | undefined
    await act(async () => payments?.click())

    expect(projectContextMock.setActiveProject).toHaveBeenCalledWith(expect.objectContaining({ id: 'project-2' }))
  })

  it('keeps a manual project selection when the catalog refreshes without a workspace project', async () => {
    const seed = () => [
      { id: 'project-1', name: 'Customer Portal', created_at: '', updated_at: '' },
      { id: 'project-2', name: 'Payments', created_at: '', updated_at: '' },
    ]
    seedProjectCatalog(seed())
    projectContextMock.activeProject = null

    const renderPage = () => root.render(
      <NavigationGuardProvider>
        <TopbarContributionProvider>
          <SettingsTopbarHarness />
          <SettingsPage theme="dark" onThemeChange={vi.fn()} />
        </TopbarContributionProvider>
      </NavigationGuardProvider>,
    )
    await act(async () => renderPage())
    await flushPromises()
    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return

    const payments = Array.from(projectSection.querySelectorAll('.settings-app-card'))
      .find(button => button.textContent?.includes('Payments')) as HTMLButtonElement | undefined
    await act(async () => payments?.click())
    expect(projectSection.querySelector('.settings-app-card.active')?.textContent).toContain('Payments')

    // A background catalog refresh delivers a new array identity. Without the
    // manual-pick fallback the cursor snaps back to the first project.
    seedProjectCatalog(seed())
    await act(async () => renderPage())
    await flushPromises()

    expect(projectSection.querySelector('.settings-app-card.active')?.textContent).toContain('Payments')
  })

  it('creates an application in the project chosen on the create row', async () => {
    seedProjectCatalog([
      { id: 'project-1', name: 'Customer Portal', created_at: '', updated_at: '' },
      { id: 'project-2', name: 'Payments', created_at: '', updated_at: '' },
    ])
    applicationContextMock.createAndSelectApplication.mockResolvedValue({
      id: 'app-new', project_id: 'project-2', name: 'Wallet', created_at: '', updated_at: '',
    })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    expect(applicationSection).toBeTruthy()
    if (!applicationSection) return

    const nameInput = applicationSection.querySelector<HTMLInputElement>('input[placeholder="Create application, e.g. ACC"]')
    const projectSelect = applicationSection.querySelector<HTMLSelectElement>('select[aria-label="Project for the new application"]')
    expect(nameInput && projectSelect).toBeTruthy()
    expect(projectSelect).toBeTruthy()
    expect(nameInput).toBeTruthy()
    if (!nameInput || !projectSelect) return
    expect(projectSelect.value).toBe('project-1')
    expect(Array.from(projectSelect.options).map(option => option.textContent)).toEqual(['Customer Portal', 'Payments'])

    await setFieldValue(nameInput, 'Wallet')
    await setFieldValue(projectSelect, 'project-2')
    const addButton = Array.from(applicationSection.querySelectorAll('button'))
      .find(button => button.textContent === 'Add Application') as HTMLButtonElement | undefined
    await act(async () => addButton?.click())
    await flushPromises()

    expect(applicationContextMock.createAndSelectApplication).toHaveBeenCalledWith('Wallet', 'project-2')
  })

  it('routes to project creation instead of offering an application in an empty domain', async () => {
    seedProjectCatalog([])
    projectContextMock.activeProject = null

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage
              theme="dark"
              onThemeChange={vi.fn()}
              domains={[retailDomain]}
              activeDomain={retailDomain}
            />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    expect(applicationSection).toBeTruthy()
    if (!applicationSection) return

    expect(applicationSection.querySelector('input[placeholder="Create application, e.g. ACC"]')).toBeNull()
    expect(applicationSection.textContent).toContain('No projects in Retail yet')
    const cta = Array.from(applicationSection.querySelectorAll('button'))
      .find(button => button.textContent === 'Create a project') as HTMLButtonElement | undefined
    expect(cta).toBeDefined()
    await act(async () => cta?.click())

    expect(container.querySelector('#settings-section-projects')?.hasAttribute('hidden')).toBe(false)
  })

  it('creates a domain without a spurious unsaved-changes prompt when the refresh takes real time', async () => {
    repositoryApiMock.createDomain.mockResolvedValue({
      domain: retailDomain,
      application_repository: { id: 'repo-r', domain_id: retailDomain.id, name: 'Application Repository', created_at: '', updated_at: '' },
      default_category: { id: 'cat-r', domain_id: retailDomain.id, repository_id: 'repo-r', name: 'Uncategorized', created_at: '', updated_at: '' },
    })
    // Stale warning from an earlier failed refresh: a successful refresh must
    // retire the crumb too, or a remount would resurrect it.
    window.sessionStorage.setItem('apexload.settings.domainWarning', JSON.stringify({
      at: Date.now(),
      value: { message: 'stale warning' },
    }))

    // The created domain joins the catalog only when the refresh resolves —
    // one macrotask later, so React renders during the flight exactly as it
    // does against a real network.
    function DeferredRefreshHarness() {
      const [domains, setDomains] = useState<Domain[]>([defaultDomain])
      const [active, setActive] = useState<Domain>(defaultDomain)
      const { runGuarded } = useNavigationGuardRunner()
      return (
        <SettingsPage
          theme="dark"
          onThemeChange={vi.fn()}
          domains={domains}
          activeDomain={active}
          onDomainChange={domain => {
            if (domain.id === active.id) {
              setActive(domain)
              return
            }
            runGuarded(() => setActive(domain))
          }}
          onDomainsRefresh={async () => {
            await new Promise(resolve => setTimeout(resolve, 0))
            setDomains([defaultDomain, retailDomain])
            return [defaultDomain, retailDomain]
          }}
        />
      )
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <DeferredRefreshHarness />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    const nameInput = domainSection?.querySelector<HTMLInputElement>('input[placeholder="Create domain, e.g. Retail"]')
    expect(nameInput).toBeTruthy()
    expect(domainSection).toBeTruthy()
    if (!nameInput || !domainSection) return
    await setFieldValue(nameInput, 'Retail')
    const addButton = Array.from(domainSection.querySelectorAll('button'))
      .find(button => button.textContent === 'Add domain') as HTMLButtonElement | undefined
    await act(async () => addButton?.click())
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    await flushPromises()

    expect(document.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(domainSection.querySelector('.settings-app-card.active')?.textContent).toContain('Retail')
    expect(window.sessionStorage.getItem('apexload.settings.domainWarning')).toBeNull()
  })

  it('writes the do-not-retry warning breadcrumb before the switch that remounts the page', async () => {
    repositoryApiMock.createDomain.mockResolvedValue({
      domain: retailDomain,
      application_repository: { id: 'repo-r', domain_id: retailDomain.id, name: 'Application Repository', created_at: '', updated_at: '' },
      default_category: { id: 'cat-r', domain_id: retailDomain.id, repository_id: 'repo-r', name: 'Uncategorized', created_at: '', updated_at: '' },
    })
    const onDomainsRefresh = vi.fn().mockRejectedValue(new Error('list unavailable'))
    // Captures what a remounting instance would see at switch time.
    const crumbsAtSwitch: Record<string, string | null> = {}
    const onDomainChange = vi.fn().mockImplementation(() => {
      crumbsAtSwitch.warning = window.sessionStorage.getItem('apexload.settings.domainWarning')
      crumbsAtSwitch.message = window.sessionStorage.getItem('apexload.settings.domainMessage')
    })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage
              theme="dark"
              onThemeChange={vi.fn()}
              domains={[defaultDomain]}
              activeDomain={defaultDomain}
              onDomainChange={onDomainChange}
              onDomainsRefresh={onDomainsRefresh}
            />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    const nameInput = domainSection?.querySelector<HTMLInputElement>('input[placeholder="Create domain, e.g. Retail"]')
    expect(nameInput).toBeTruthy()
    expect(domainSection).toBeTruthy()
    if (!nameInput || !domainSection) return
    await setFieldValue(nameInput, 'Retail')
    const addButton = Array.from(domainSection.querySelectorAll('button'))
      .find(button => button.textContent === 'Add domain') as HTMLButtonElement | undefined
    await act(async () => addButton?.click())
    await flushPromises()

    expect(onDomainChange).toHaveBeenCalledWith(retailDomain)
    // The reconciliation ran and failed BEFORE the switch, so the remounting
    // instance can read both outcomes.
    expect(crumbsAtSwitch.warning).toBeTruthy()
    expect(crumbsAtSwitch.message).toBeTruthy()
    expect(onDomainsRefresh).toHaveBeenCalled()
  })

  it('retiring the reconciliation warning by retry also clears its breadcrumb', async () => {
    window.sessionStorage.setItem('apexload.settings.domainWarning', JSON.stringify({
      at: Date.now(),
      value: { message: 'Domain "Retail" was created, but the domain list could not be refreshed. The create succeeded—do not create it again. Retry synchronization below.', preferredId: retailDomain.id },
    }))
    const onDomainsRefresh = vi.fn().mockResolvedValue([defaultDomain, retailDomain])

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage
              theme="dark"
              onThemeChange={vi.fn()}
              domains={[defaultDomain, retailDomain]}
              activeDomain={retailDomain}
              onDomainsRefresh={onDomainsRefresh}
            />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Domains')
    const domainSection = container.querySelector('#settings-section-domains')
    expect(domainSection?.textContent).toContain('The create succeeded—do not create it again.')

    const retry = Array.from(domainSection?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Retry') as HTMLButtonElement | undefined
    expect(retry).toBeDefined()
    await act(async () => retry?.click())
    await flushPromises()

    expect(domainSection?.textContent).not.toContain('The create succeeded—do not create it again.')
    expect(window.sessionStorage.getItem('apexload.settings.domainWarning')).toBeNull()
  })

  it('surfaces a domain outcome breadcrumb after the switch-driven remount', async () => {
    window.sessionStorage.setItem('apexload.settings.domainMessage', JSON.stringify({
      at: Date.now(),
      value: 'Domain "Retail" created.',
    }))
    window.sessionStorage.setItem('apexload.settings.domainWarning', JSON.stringify({
      at: Date.now(),
      value: { message: 'Domain "Retail" was created, but the domain list could not be refreshed. The create succeeded—do not create it again. Retry synchronization below.' },
    }))

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage
              theme="dark"
              onThemeChange={vi.fn()}
              domains={[defaultDomain, retailDomain]}
              activeDomain={retailDomain}
            />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Domains')

    // The outcome message surfaces through the section-message aggregation,
    // the do-not-retry warning renders inline in the domain section.
    expect(container.textContent).toContain('Domain "Retail" created.')
    expect(container.querySelector('#settings-section-domains')?.textContent)
      .toContain('The create succeeded—do not create it again.')
  })

  it('ignores a double-click on Add Application while the create is in flight', async () => {
    seedProjectCatalog([{ id: 'project-1', name: 'Customer Portal', created_at: '', updated_at: '' }])
    let resolveCreate: (value: Application) => void = () => {}
    applicationContextMock.createAndSelectApplication.mockImplementation(
      () => new Promise<Application>(resolve => { resolveCreate = resolve }),
    )

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const nameInput = applicationSection?.querySelector<HTMLInputElement>('input[placeholder="Create application, e.g. ACC"]')
    expect(nameInput).toBeTruthy()
    expect(applicationSection).toBeTruthy()
    if (!applicationSection || !nameInput) return
    await setFieldValue(nameInput, 'Wallet')

    const addButton = Array.from(applicationSection.querySelectorAll('button'))
      .find(button => button.textContent === 'Add Application') as HTMLButtonElement | undefined
    await act(async () => addButton?.click())
    await act(async () => addButton?.click())
    expect(applicationContextMock.createAndSelectApplication).toHaveBeenCalledTimes(1)
    expect(addButton?.disabled).toBe(true)

    await act(async () => {
      resolveCreate({ id: 'app-new', project_id: 'project-1', name: 'Wallet', created_at: '', updated_at: '' })
    })
    await flushPromises()
    expect(applicationContextMock.createAndSelectApplication).toHaveBeenCalledTimes(1)
  })

  it('guards an edited pool quota before switching the selected project', async () => {
    const firstProject = {
      id: 'project-1',
      name: 'Customer Portal',
      settings: { pool_quotas: { 'pool-east': { max_vusers: 100 } } },
      created_at: '',
      updated_at: '',
    }
    const secondProject = { id: 'project-2', name: 'Payments', settings: {}, created_at: '', updated_at: '' }
    seedProjectCatalog([firstProject, secondProject])
    fleetApiMock.listFleetPools.mockResolvedValue({ fleet_pools: [{ id: 'pool-east', name: 'East', status: 'active' }], count: 1 })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Projects & compliance')
    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    if (!projectSection) return
    await selectSettingsSubnav(projectSection, 'Limits')
    const quotaInput = projectSection.querySelector<HTMLInputElement>('.pp-row input[type="number"]')
    expect(quotaInput).toBeTruthy()
    if (!quotaInput) return
    await setFieldValue(quotaInput, '250')

    const payments = Array.from(projectSection.querySelectorAll('.settings-app-card'))
      .find(button => button.textContent?.includes('Payments')) as HTMLButtonElement | undefined
    await act(async () => payments?.click())
    expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
    expect(projectSection.querySelector('.settings-app-card.active')?.textContent).toContain('Customer Portal')

    const discard = Array.from(document.querySelectorAll('.unsaved-changes-modal button'))
      .find(button => button.textContent === 'Discard changes') as HTMLButtonElement | undefined
    await act(async () => discard?.click())
    expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
    expect(projectSection.querySelector('.settings-app-card.active')?.textContent).toContain('Payments')
    expect(projectApiMock.updateProject).not.toHaveBeenCalled()
    expect(projectContextMock.setActiveProject).toHaveBeenCalledWith(expect.objectContaining({ id: 'project-2' }))
  })

  it('saves a release rename in its originating application before completing a guarded application switch', async () => {
    const applicationA = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    const applicationB = { id: 'app-b', project_id: 'project-1', name: 'Payments', created_at: '', updated_at: '' }
    const releaseA = { id: 'release-a', application_id: applicationA.id, name: '1.0', created_at: '', updated_at: '' }
    const releaseB = { id: 'release-b', application_id: applicationB.id, name: '2.0', created_at: '', updated_at: '' }
    const renamedReleaseA = { ...releaseA, name: '1.0 Renamed' }
    let renameCommitted = false
    Object.assign(applicationContextMock, {
      applications: [applicationA, applicationB],
      activeApplication: applicationA,
      releases: [releaseA],
      activeRelease: releaseA,
    })
    applicationApiMock.updateRelease.mockImplementation(async () => {
      renameCommitted = true
      return renamedReleaseA
    })
    applicationApiMock.listReleases.mockImplementation(async (applicationId: string) => ({
      releases: applicationId === applicationA.id
        ? [renameCommitted ? renamedReleaseA : releaseA]
        : [releaseB],
    }))

    const renderPage = () => root.render(
      <NavigationGuardProvider>
        <TopbarContributionProvider>
          <SettingsTopbarHarness />
          <SettingsPage theme="dark" onThemeChange={vi.fn()} />
        </TopbarContributionProvider>
      </NavigationGuardProvider>,
    )
    await act(async () => renderPage())
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const releaseRow = applicationSection?.querySelector('.settings-release-row')
    const rename = Array.from(releaseRow?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Edit') as HTMLButtonElement | undefined
    await act(async () => rename?.click())
    const renameInput = releaseRow?.querySelector('input') as HTMLInputElement | null
    expect(renameInput).toBeTruthy()
    expect(applicationSection).toBeTruthy()
    if (!renameInput || !applicationSection) return
    await setFieldValue(renameInput, renamedReleaseA.name)

    const payments = Array.from(applicationSection.querySelectorAll('.settings-app-card'))
      .find(button => button.textContent?.includes(applicationB.name)) as HTMLButtonElement | undefined
    await act(async () => payments?.click())
    expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
    expect(applicationContextMock.setActiveApplication).not.toHaveBeenCalled()

    // Simulate another application-scope source changing while the guarded
    // transition is pending. The hidden draft must remain bound to app A.
    Object.assign(applicationContextMock, {
      activeApplication: applicationB,
      releases: [releaseB],
      activeRelease: releaseB,
    })
    await act(async () => renderPage())
    await flushPromises()
    const save = Array.from(document.querySelectorAll('.unsaved-changes-modal button'))
      .find(button => button.textContent === 'Save changes') as HTMLButtonElement | undefined
    await act(async () => save?.click())
    await flushPromises()
    await flushPromises()

    expect(applicationApiMock.updateRelease).toHaveBeenCalledWith(releaseA.id, { name: renamedReleaseA.name, updated_at: releaseA.updated_at })
    expect(applicationContextMock.refreshReleases).toHaveBeenCalledWith(applicationA.id, { preserveRelease: renamedReleaseA })
    expect(applicationApiMock.listReleases).toHaveBeenCalledWith(applicationA.id, true)
    expect(applicationContextMock.setActiveApplication).toHaveBeenCalledWith(applicationB)
    expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
    expect(applicationSection.textContent).toContain(releaseB.name)
    expect(applicationSection.textContent).not.toContain(renamedReleaseA.name)
  })

  it('hides the previous applications releases while the next catalog is loading', async () => {
    const applicationA = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    const applicationB = { id: 'app-b', project_id: 'project-1', name: 'Payments', created_at: '', updated_at: '' }
    const releaseA = { id: 'release-a', application_id: applicationA.id, name: 'App A Only', created_at: '', updated_at: '' }
    Object.assign(applicationContextMock, {
      applications: [applicationA, applicationB],
      activeApplication: applicationA,
      releases: [releaseA],
      activeRelease: releaseA,
    })
    applicationApiMock.listReleases
      .mockResolvedValueOnce({ releases: [releaseA] })
      .mockImplementationOnce(() => new Promise(() => undefined))

    const renderPage = () => root.render(
      <NavigationGuardProvider>
        <TopbarContributionProvider>
          <SettingsTopbarHarness />
          <SettingsPage theme="dark" onThemeChange={vi.fn()} />
        </TopbarContributionProvider>
      </NavigationGuardProvider>,
    )
    await act(async () => renderPage())
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    expect(applicationSection?.textContent).toContain(releaseA.name)

    Object.assign(applicationContextMock, {
      activeApplication: applicationB,
      releases: [],
      activeRelease: null,
    })
    await act(async () => renderPage())

    expect(applicationSection?.textContent).not.toContain(releaseA.name)
    expect(applicationSection?.querySelectorAll('.settings-release-row')).toHaveLength(0)
  })

  it('discards a release rename before completing a guarded application switch', async () => {
    const applicationA = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    const applicationB = { id: 'app-b', project_id: 'project-1', name: 'Payments', created_at: '', updated_at: '' }
    const releaseA = { id: 'release-a', application_id: applicationA.id, name: '1.0', created_at: '', updated_at: '' }
    Object.assign(applicationContextMock, {
      applications: [applicationA, applicationB],
      activeApplication: applicationA,
      releases: [releaseA],
      activeRelease: releaseA,
    })
    applicationApiMock.listReleases.mockResolvedValue({ releases: [releaseA] })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const releaseRow = applicationSection?.querySelector('.settings-release-row')
    const rename = Array.from(releaseRow?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Edit') as HTMLButtonElement | undefined
    await act(async () => rename?.click())
    const renameInput = releaseRow?.querySelector('input') as HTMLInputElement | null
    expect(renameInput).toBeTruthy()
    expect(applicationSection).toBeTruthy()
    if (!renameInput || !applicationSection) return
    await setFieldValue(renameInput, '1.0 Draft')

    const payments = Array.from(applicationSection.querySelectorAll('.settings-app-card'))
      .find(button => button.textContent?.includes(applicationB.name)) as HTMLButtonElement | undefined
    await act(async () => payments?.click())
    expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
    expect(applicationContextMock.setActiveApplication).not.toHaveBeenCalled()
    const discard = Array.from(document.querySelectorAll('.unsaved-changes-modal button'))
      .find(button => button.textContent === 'Discard changes') as HTMLButtonElement | undefined
    await act(async () => discard?.click())

    expect(applicationApiMock.updateRelease).not.toHaveBeenCalled()
    expect(applicationContextMock.setActiveApplication).toHaveBeenCalledWith(applicationB)
    expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
    expect(releaseRow?.querySelector('input')).toBeNull()
    expect(releaseRow?.textContent).toContain(releaseA.name)
  })

  it('locks an application rename to the application that started the edit', async () => {
    const applicationA = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    const applicationB = { id: 'app-b', project_id: 'project-1', name: 'Payments', created_at: '', updated_at: '' }
    const renamedA = { ...applicationA, name: 'Checkout Renamed' }
    Object.assign(applicationContextMock, {
      applications: [applicationA, applicationB],
      activeApplication: applicationA,
    })
    applicationApiMock.updateApplication.mockResolvedValue(renamedA)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    expect(applicationSection).toBeTruthy()
    if (!applicationSection) return
    await act(async () => findButton('Edit')?.click())

    const currentRow = Array.from(applicationSection.querySelectorAll('.setting-row')).find(row => row.textContent?.includes('Current Application'))
    const renameInput = currentRow?.querySelector('input') as HTMLInputElement | null
    expect(renameInput).toBeTruthy()
    if (!renameInput) return
    const paymentsButton = Array.from(applicationSection.querySelectorAll('.settings-app-card')).find(button => button.textContent?.includes('Payments')) as HTMLButtonElement | undefined
    expect(paymentsButton?.disabled).toBe(true)

    Object.assign(applicationContextMock, { activeApplication: applicationB })
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await setFieldValue(renameInput, 'Checkout Renamed')
    const save = Array.from(currentRow?.querySelectorAll('button') || []).find(button => button.textContent === 'Save') as HTMLButtonElement | undefined
    await act(async () => save?.click())
    await flushPromises()

    expect(applicationApiMock.updateApplication).toHaveBeenCalledWith('app-a', { name: 'Checkout Renamed', updated_at: applicationA.updated_at })
    expect(applicationContextMock.setActiveApplication).toHaveBeenCalledWith(renamedA)
  })

  it('keeps a committed application rename successful when list reconciliation fails', async () => {
    const original = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    const updated = { ...original, name: 'Checkout Renamed' }
    Object.assign(applicationContextMock, {
      applications: [original],
      activeApplication: original,
    })
    applicationApiMock.updateApplication.mockResolvedValue(updated)
    applicationContextMock.refreshApplications.mockRejectedValueOnce(new Error('list unavailable'))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    expect(applicationSection).toBeTruthy()
    if (!applicationSection) return

    await act(async () => findButton('Edit')?.click())
    const currentRow = Array.from(applicationSection.querySelectorAll('.setting-row')).find(row => row.textContent?.includes('Current Application'))
    const renameInput = currentRow?.querySelector('input') as HTMLInputElement | null
    expect(renameInput).toBeTruthy()
    if (!renameInput) return
    await setFieldValue(renameInput, 'Checkout Renamed')
    const save = Array.from(currentRow?.querySelectorAll('button') || []).find(button => button.textContent === 'Save') as HTMLButtonElement | undefined
    await act(async () => save?.click())
    await flushPromises()

    expect(applicationApiMock.updateApplication).toHaveBeenCalledTimes(1)
    expect(applicationContextMock.setActiveApplication).toHaveBeenCalledWith(updated)
    expect(currentRow?.querySelector('input')).toBeNull()
    expect(applicationSection.textContent).toContain('Application "Checkout Renamed" was renamed, but the application list could not be refreshed.')
    expect(applicationSection.textContent).not.toContain('Unable to rename application')

    const retry = Array.from(applicationSection.querySelectorAll('button')).find(button => button.textContent === 'Retry') as HTMLButtonElement | undefined
    await act(async () => retry?.click())
    await flushPromises()

    expect(applicationContextMock.refreshApplications).toHaveBeenCalledTimes(2)
    expect(applicationApiMock.updateApplication).toHaveBeenCalledTimes(1)
    expect(applicationSection.textContent).not.toContain('was renamed, but the application list could not be refreshed')
  })

  it('does not repeat a committed application delete when list reconciliation fails', async () => {
    const application = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    Object.assign(applicationContextMock, {
      applications: [application],
      activeApplication: application,
    })
    applicationApiMock.deleteApplication.mockResolvedValue({
      deleted: application.id,
      external_secret_cleanup_required: true,
      external_secret_cleanup_names: ['EXTERNAL_LOGIN'],
      external_secret_cleanup_prefix: 'apexload-p-example-',
    })
    applicationContextMock.refreshApplications.mockRejectedValueOnce(new Error('list unavailable'))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const currentRow = Array.from(applicationSection?.querySelectorAll('.setting-row') || []).find(row => row.textContent?.includes('Current Application'))
    const deleteButton = Array.from(currentRow?.querySelectorAll('button') || []).find(button => button.textContent === 'Delete') as HTMLButtonElement | undefined
    expect(deleteButton).toBeTruthy()
    expect(applicationSection).toBeTruthy()
    if (!deleteButton || !applicationSection) return
    await act(async () => deleteButton.click())
    const confirm = Array.from(container.querySelectorAll('[role="dialog"] button')).find(button => button.textContent === 'Delete Application') as HTMLButtonElement | undefined
    expect(confirm).toBeTruthy()
    await act(async () => confirm?.click())
    await flushPromises()

    expect(applicationApiMock.deleteApplication).toHaveBeenCalledTimes(1)
    expect(applicationContextMock.removeApplication).toHaveBeenCalledWith(application.id)
    expect(applicationSection.textContent).toContain('The delete succeeded—do not delete again.')
    expect(applicationSection.textContent).toContain('An administrator must remove external secrets: EXTERNAL_LOGIN')
    expect(applicationSection.textContent).not.toContain('Unable to delete application')

    const retry = Array.from(applicationSection.querySelectorAll('button')).find(button => button.textContent === 'Retry') as HTMLButtonElement | undefined
    await act(async () => retry?.click())
    await flushPromises()

    expect(applicationContextMock.refreshApplications).toHaveBeenCalledTimes(2)
    expect(applicationApiMock.deleteApplication).toHaveBeenCalledTimes(1)
  })

  it('keeps a committed release rename visible when release reconciliation fails', async () => {
    const application = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    const original = { id: 'release-a', application_id: application.id, name: '1.0', created_at: '', updated_at: '' }
    const updated = { ...original, name: '1.0 Renamed' }
    Object.assign(applicationContextMock, {
      applications: [application],
      activeApplication: application,
      releases: [original],
      activeRelease: original,
    })
    applicationApiMock.listReleases.mockResolvedValue({ releases: [updated] })
    applicationApiMock.updateRelease.mockResolvedValue(updated)
    applicationContextMock.refreshReleases.mockRejectedValueOnce(new Error('release list unavailable'))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const releaseRow = applicationSection?.querySelector('.settings-release-row')
    const renameButton = Array.from(releaseRow?.querySelectorAll('button') || []).find(button => button.textContent === 'Edit') as HTMLButtonElement | undefined
    expect(renameButton).toBeTruthy()
    expect(applicationSection).toBeTruthy()
    expect(releaseRow).toBeTruthy()
    if (!renameButton || !releaseRow || !applicationSection) return
    await act(async () => renameButton.click())
    const renameInput = releaseRow.querySelector('input') as HTMLInputElement | null
    expect(renameInput).toBeTruthy()
    if (!renameInput) return
    await setFieldValue(renameInput, updated.name)
    const save = Array.from(releaseRow.querySelectorAll('button')).find(button => button.textContent === 'Save') as HTMLButtonElement | undefined
    await act(async () => save?.click())
    await flushPromises()

    expect(applicationApiMock.updateRelease).toHaveBeenCalledTimes(1)
    expect(releaseRow.querySelector('input')).toBeNull()
    expect(releaseRow.textContent).toContain(updated.name)
    expect(applicationSection.textContent).toContain('The rename succeeded—do not rename again.')
    expect(applicationSection.textContent).not.toContain('Unable to rename release')

    const retry = Array.from(applicationSection.querySelectorAll('button')).find(button => button.textContent === 'Retry') as HTMLButtonElement | undefined
    await act(async () => retry?.click())
    await flushPromises()

    expect(applicationContextMock.refreshReleases).toHaveBeenCalledTimes(2)
    expect(applicationApiMock.updateRelease).toHaveBeenCalledTimes(1)
  })

  it('keeps a committed release rename through a stale successful catalog and accepts a newer snapshot', async () => {
    const application = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    const original = { id: 'release-a', application_id: application.id, name: '1.0', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    const committed = { ...original, name: '1.0 Renamed', updated_at: '2026-05-16T00:00:00Z' }
    const newer = { ...original, name: '1.0 Final', updated_at: '2026-05-17T00:00:00Z' }
    Object.assign(applicationContextMock, {
      applications: [application],
      activeApplication: application,
      releases: [original],
      activeRelease: original,
    })
    applicationApiMock.listReleases
      .mockResolvedValueOnce({ releases: [original] })
      .mockResolvedValueOnce({ releases: [original] })
      .mockResolvedValueOnce({ releases: [newer] })
    applicationApiMock.updateRelease.mockResolvedValue(committed)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const releaseRow = applicationSection?.querySelector('.settings-release-row')
    const rename = Array.from(releaseRow?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Edit') as HTMLButtonElement | undefined
    await act(async () => rename?.click())
    const renameInput = releaseRow?.querySelector('input') as HTMLInputElement | null
    expect(renameInput).toBeTruthy()
    expect(releaseRow).toBeTruthy()
    if (!renameInput || !releaseRow) return
    await setFieldValue(renameInput, committed.name)
    const save = Array.from(releaseRow.querySelectorAll('button'))
      .find(button => button.textContent === 'Save') as HTMLButtonElement | undefined
    await act(async () => save?.click())
    await flushPromises()

    expect(releaseRow.textContent).toContain(committed.name)

    Object.assign(applicationContextMock, { releases: [newer], activeRelease: newer })
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    expect(applicationSection?.querySelector('.settings-release-row')?.textContent).toContain(newer.name)
  })

  it('keeps a deleted release tombstoned when successful reconciliation is stale', async () => {
    const application = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    const original = { id: 'release-a', application_id: application.id, name: '1.0', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    Object.assign(applicationContextMock, {
      applications: [application],
      activeApplication: application,
      releases: [original],
      activeRelease: original,
    })
    applicationApiMock.listReleases
      .mockResolvedValueOnce({ releases: [original] })
      .mockResolvedValueOnce({ releases: [original] })
    applicationApiMock.deleteRelease.mockResolvedValue({ deleted: original.id })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const deleteButton = Array.from(applicationSection?.querySelectorAll('.settings-release-row button') || [])
      .find(button => button.textContent === 'Delete') as HTMLButtonElement | undefined
    await act(async () => deleteButton?.click())
    const confirm = Array.from(container.querySelectorAll('[role="dialog"] button'))
      .find(button => button.textContent === 'Delete Release') as HTMLButtonElement | undefined
    await act(async () => confirm?.click())
    await flushPromises()

    expect(applicationApiMock.deleteRelease).toHaveBeenCalledTimes(1)
    expect(applicationContextMock.removeRelease).toHaveBeenCalledWith(original.id)
    expect(applicationSection?.querySelector('.settings-release-row')).toBeNull()
    expect(applicationSection?.textContent).toContain('No releases yet for this application.')
  })

  it('keeps a committed release archive visible when successful reconciliation is stale', async () => {
    const application = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    const original = { id: 'release-a', application_id: application.id, name: '1.0', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    const archived = {
      ...original,
      updated_at: '2026-05-16T00:00:00Z',
      archived_at: '2026-05-16T00:00:00Z',
    }
    Object.assign(applicationContextMock, {
      applications: [application],
      activeApplication: application,
      releases: [original],
      activeRelease: original,
    })
    applicationApiMock.listReleases
      .mockResolvedValueOnce({ releases: [original] })
      .mockResolvedValueOnce({ releases: [original] })
    applicationApiMock.archiveRelease.mockResolvedValue(archived)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const archive = Array.from(applicationSection?.querySelectorAll('.settings-release-row button') || [])
      .find(button => button.textContent === 'Archive') as HTMLButtonElement | undefined
    await act(async () => archive?.click())
    const confirm = Array.from(container.querySelectorAll('[role="dialog"] button'))
      .find(button => button.textContent === 'Archive Release') as HTMLButtonElement | undefined
    await act(async () => confirm?.click())
    await flushPromises()

    const releaseRow = applicationSection?.querySelector('.settings-release-row')
    expect(applicationApiMock.archiveRelease).toHaveBeenCalledTimes(1)
    expect(releaseRow?.textContent).toContain('Archived')
    expect(Array.from(releaseRow?.querySelectorAll('button') || []).some(button => button.textContent === 'Archive')).toBe(false)
  })

  it.each(['unchanged', 'recheck', 'unmount'] as const)('fences a guarded application rename when authority is %s', async (transition) => {
    const registered: Array<{ guard: NavigationGuard; dirty: boolean }> = []
    const registrar = (guard: NavigationGuard, dirty: boolean) => {
      registered.push({ guard, dirty })
      return () => {}
    }
    const original = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    const updated = { ...original, name: 'Checkout Renamed', updated_at: '2026-05-16T00:00:00Z' }
    Object.assign(applicationContextMock, { applications: [original], activeApplication: original })
    applicationApiMock.updateApplication.mockResolvedValue(updated)

    const render = (pending: boolean) => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={registrar}>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} authorityRefreshPending={pending} />
          </TopbarContributionProvider>
        </NavigationGuardRegisterContext.Provider>,
      )
    }
    await act(async () => render(false))
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const currentRow = Array.from(applicationSection?.querySelectorAll('.setting-row') || [])
      .find(row => row.textContent?.includes('Current Application'))
    const rename = Array.from(currentRow?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Edit') as HTMLButtonElement | undefined
    await act(async () => rename?.click())
    const input = currentRow?.querySelector<HTMLInputElement>('input')
    if (!input) throw new Error('Application name editor did not open')
    await setFieldValue(input, updated.name)

    const latest = registered.filter(entry => entry.guard.id === 'system-settings').pop()
    expect(latest?.dirty).toBe(true)
    expect(latest?.guard.isDirty()).toBe(true)
    if (transition === 'unmount') {
      await act(async () => root.render(null))
      await act(async () => {
        expect(await latest?.guard.save()).toBe(false)
      })
      expect(applicationApiMock.updateApplication).not.toHaveBeenCalled()
      return
    }
    if (transition === 'recheck') {
      await act(async () => render(true))
      await act(async () => {
        expect(await latest?.guard.save()).toBe(false)
      })
      expect(applicationApiMock.updateApplication).not.toHaveBeenCalled()
      await act(async () => render(false))
    }
    await act(async () => {
      expect(await latest?.guard.save()).toBe(true)
    })
    await flushPromises()

    expect(applicationApiMock.updateApplication).toHaveBeenCalledWith(original.id, { name: updated.name, updated_at: original.updated_at })
    expect(applicationContextMock.setActiveApplication).toHaveBeenCalledWith(updated)
    expect(currentRow?.querySelector('input')).toBeNull()
    expect(latest?.guard.isDirty()).toBe(false)
  })

  it('discards a release rename draft through the page navigation guard', async () => {
    const registered: Array<{ guard: NavigationGuard; dirty: boolean }> = []
    const registrar = (guard: NavigationGuard, dirty: boolean) => {
      registered.push({ guard, dirty })
      return () => {}
    }
    const application = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    const release = { id: 'release-a', application_id: application.id, name: '1.0', created_at: '2026-05-15T00:00:00Z', updated_at: '2026-05-15T00:00:00Z' }
    Object.assign(applicationContextMock, {
      applications: [application],
      activeApplication: application,
      releases: [release],
      activeRelease: release,
    })
    applicationApiMock.listReleases.mockResolvedValue({ releases: [release] })

    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={registrar}>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const releaseRow = applicationSection?.querySelector('.settings-release-row')
    const rename = Array.from(releaseRow?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Edit') as HTMLButtonElement | undefined
    await act(async () => rename?.click())
    const input = releaseRow?.querySelector('input') as HTMLInputElement | null
    expect(input).toBeTruthy()
    if (!input) return
    await setFieldValue(input, '1.0 Draft')

    const latest = registered.filter(entry => entry.guard.id === 'system-settings').pop()
    expect(latest?.dirty).toBe(true)
    expect(latest?.guard.isDirty()).toBe(true)
    await act(async () => latest?.guard.discard())

    expect(applicationApiMock.updateRelease).not.toHaveBeenCalled()
    expect(releaseRow?.querySelector('input')).toBeNull()
    expect(releaseRow?.textContent).toContain(release.name)
    expect(latest?.guard.isDirty()).toBe(false)
  })

  it('tombstones an archived release before failed list reconciliation', async () => {
    const application = { id: 'app-a', project_id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }
    const original = { id: 'release-a', application_id: application.id, name: '1.0', created_at: '', updated_at: '' }
    const archived = { ...original, archived_at: '2026-08-03T12:00:00Z' }
    Object.assign(applicationContextMock, {
      applications: [application],
      activeApplication: application,
      releases: [original],
      activeRelease: original,
    })
    applicationApiMock.listReleases
      .mockResolvedValueOnce({ releases: [original] })
      .mockResolvedValue({ releases: [archived] })
    applicationApiMock.archiveRelease.mockResolvedValue(archived)
    applicationContextMock.refreshReleases.mockRejectedValueOnce(new Error('release list unavailable'))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()
    await selectTopLevelSettingsTab('Applications & releases')
    const applicationSection = container.querySelector('#settings-section-applications')
    const archive = Array.from(applicationSection?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Archive') as HTMLButtonElement | undefined
    await act(async () => archive?.click())
    const confirm = Array.from(container.querySelectorAll('[role="dialog"] button'))
      .find(button => button.textContent === 'Archive Release') as HTMLButtonElement | undefined
    await act(async () => confirm?.click())
    await flushPromises()

    expect(applicationApiMock.archiveRelease).toHaveBeenCalledTimes(1)
    expect(applicationContextMock.removeRelease).toHaveBeenCalledWith(original.id)
    expect(applicationSection?.textContent).toContain('The archive succeeded—do not archive again.')

    const retry = Array.from(applicationSection?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Retry') as HTMLButtonElement | undefined
    await act(async () => retry?.click())
    await flushPromises()
    expect(applicationApiMock.archiveRelease).toHaveBeenCalledTimes(1)
  })

  it('restores a telemetry budget via Reset to default and accepts explicit 0 as disabled', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdsSection).toBeTruthy()
    if (!thresholdsSection) return
    const sampleAgeInput = findSettingInput(thresholdsSection, 'Max Telemetry Sample Age (ms)')
    expect(sampleAgeInput).toBeTruthy()
    if (!sampleAgeInput) return

    await setFieldValue(sampleAgeInput, '900')
    const resetButton = Array.from(thresholdsSection.querySelectorAll('button')).find(button => button.textContent?.includes('Reset to default (2000 ms)'))
    expect(resetButton).toBeTruthy()
    if (!resetButton) return
    await act(async () => {
      resetButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(sampleAgeInput.value).toBe('2000')

    await setFieldValue(sampleAgeInput, '')
    expect(thresholdsSection.textContent).toContain('Max telemetry sample age is always enforced.')
    const saveButton = findButton('Save pending settings') || findButton('No pending settings')
    expect(saveButton?.disabled).toBe(true)

    await setFieldValue(sampleAgeInput, '0')
    expect(thresholdsSection.textContent).not.toContain('Max telemetry sample age is always enforced.')
  })

  it('allows 0 P99 stop samples as the documented alert-only setting', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdsSection).toBeTruthy()
    if (!thresholdsSection) return
    const samplesInput = findSettingInput(thresholdsSection, 'P99 Stop After Breached Samples')
    expect(samplesInput?.min).toBe('0')
    expect(samplesInput).toBeTruthy()
    if (!samplesInput) return

    await setFieldValue(samplesInput, '0')
    expect(thresholdsSection.textContent).not.toContain('P99 stop samples must be an integer')
  })

  it('shows the fleet ordering error under the saturated slots field', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')
    expect(thresholdsSection).toBeTruthy()
    if (!thresholdsSection) return
    const constrainedInput = findSettingInput(thresholdsSection, 'Fleet Constrained Free Slots')
    const saturatedInput = findSettingInput(thresholdsSection, 'Fleet Saturated Free Slots')
    expect(saturatedInput).toBeTruthy()
    expect(constrainedInput).toBeTruthy()
    if (!constrainedInput || !saturatedInput) return

    await setFieldValue(constrainedInput, '5')
    await setFieldValue(saturatedInput, '5')
    expect(thresholdsSection.textContent).toContain('Fleet saturated free slots must be less than fleet constrained free slots.')

    await setFieldValue(saturatedInput, '2')
    expect(thresholdsSection.textContent).not.toContain('Fleet saturated free slots must be less than fleet constrained free slots.')
  })

  it('offers fleet pools for reservation scoping and excludes pool-scoped rows from the usage summary', async () => {
    fleetApiMock.listFleetPools.mockResolvedValue({
      fleet_pools: [{ id: 'pool-1', name: 'US East', cloud_provider: 'aws', status: 'active' }],
      count: 1,
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    await selectSettingsSubnav(capacitySection, 'Standing allocations')

    const reservationSection = container.querySelector('[data-testid="capacity-reservations"]')
    expect(reservationSection).toBeTruthy()
    if (!reservationSection) return
    const addButton = Array.from(reservationSection.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Add standing allocation')
    expect(addButton).toBeTruthy()
    if (!addButton) return
    await act(async () => {
      addButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const projectInput = reservationSection.querySelector('select[aria-label="Reservation project"]') as HTMLSelectElement | null
    expect(projectInput).toBeTruthy()
    if (!projectInput) return
    await setFieldValue(projectInput, 'project-1')

    const summary = container.querySelector('[data-testid="reservation-usage-summary"]')
    expect(summary?.textContent).toContain('1 of 1 generator reserved')

    const poolSelect = reservationSection.querySelector('select[aria-label="Reservation pool"]') as HTMLSelectElement | null
    expect(poolSelect).toBeTruthy()
    if (!poolSelect) return
    expect(Array.from(poolSelect.options).map(option => option.textContent)).toEqual(['Global envelope', 'US East'])

    // Pool-scoped reservations draw from the pool envelope, not the global sum.
    await setFieldValue(poolSelect, 'pool-1')
    expect(summary?.textContent).toContain('0 of 1 generator reserved')
  })

  it('surfaces unknown fleet pool reservation errors immediately when async fleet pools load', async () => {
    const baseSettings = await apiMock.getSystemSettings()
    apiMock.getSystemSettings.mockResolvedValue({
      ...baseSettings,
      capacity_planning: {
        ...baseSettings.capacity_planning,
        reservations: [{ project_id: 'project-1', reserved_generators: 1, pool_id: 'deleted-pool' }],
      },
    })
    const poolResolvers: Array<(value: { fleet_pools: Array<{ id: string; name: string; status: string }>; count: number }) => void> = []
    fleetApiMock.listFleetPools.mockImplementation(() => new Promise(resolve => { poolResolvers.push(resolve) }))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')!
    await selectSettingsSubnav(capacitySection, 'Standing allocations')
    const poolSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Reservation pool"]')!
    expect(poolResolvers.length).toBeGreaterThan(0)
    expect(poolSelect.value).toBe('deleted-pool')
    expect(poolSelect.getAttribute('aria-invalid')).toBeNull()
    expect(container.querySelector('.settings-errors')).toBeNull()

    await act(async () => {
      poolResolvers.forEach(resolve => resolve({ fleet_pools: [{ id: 'pool-1', name: 'US East', status: 'active' }], count: 1 }))
    })
    await flushPromises()

    expect(poolSelect.getAttribute('aria-invalid')).toBe('true')
    expect(document.getElementById(poolSelect.getAttribute('aria-describedby') || '')?.textContent).toBe('Reservation 1 references an unknown fleet pool.')
    expect(container.querySelector('.settings-errors')?.textContent).toContain('Reservation 1 references an unknown fleet pool.')
  })

  it('shows the overbooking validation error before save', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    await selectTopLevelSettingsTab('Capacity planning')
    const capacitySection = container.querySelector('#settings-section-capacity')
    expect(capacitySection).toBeTruthy()
    if (!capacitySection) return
    await selectSettingsSubnav(capacitySection, 'Standing allocations')

    const reservationSection = container.querySelector('[data-testid="capacity-reservations"]')
    expect(reservationSection).toBeTruthy()
    if (!reservationSection) return
    const addButton = Array.from(reservationSection.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Add standing allocation')
    expect(addButton).toBeTruthy()
    if (!addButton) return
    await act(async () => {
      addButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const projectInput = reservationSection.querySelector('select[aria-label="Reservation project"]') as HTMLSelectElement | null
    const generatorsInput = reservationSection.querySelector('input[aria-label="Reserved generators"]') as HTMLInputElement | null
    expect(generatorsInput).toBeTruthy()
    expect(projectInput).toBeTruthy()
    if (!projectInput || !generatorsInput) return
    await setFieldValue(projectInput, 'project-1')
    await setFieldValue(generatorsInput, '4')

    expect(capacitySection.textContent).toContain('Always-active global reservations (4) exceed configured available generators (1).')
    const saveButton = findButton('Save pending settings') || findButton('No pending settings')
    expect(saveButton?.disabled).toBe(true)
  })

  it('serializes save and reset mutations while freezing editable and recovery controls', async () => {
    let resolveUpdate: (() => void) | undefined
    apiMock.updateSystemSettings.mockReset()
    apiMock.updateSystemSettings.mockImplementation((nextSettings) => new Promise(resolve => {
      resolveUpdate = () => resolve({
        ...nextSettings,
        revision: `ss-${'b'.repeat(64)}`,
      })
    }))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    const maxConcurrentInput = generalSection
      ? findSettingInput(generalSection, 'Max Concurrent Tests')
      : null
    expect(maxConcurrentInput).toBeTruthy()
    if (!maxConcurrentInput) return
    await setFieldValue(maxConcurrentInput, '12')

    const resetButton = findButton('Reset All Settings to Defaults')
    expect(resetButton).toBeTruthy()
    if (!resetButton) return
    await act(async () => {
      resetButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const dialog = container.querySelector('[role="dialog"]')
    const resetConfirm = Array.from(dialog?.querySelectorAll('button') || [])
      .find(button => button.textContent === 'Reset All Settings')
    const saveButton = findButton('Save pending settings')
    expect(resetConfirm).toBeTruthy()
    expect(saveButton).toBeTruthy()
    if (!resetConfirm || !saveButton) return

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      resetConfirm.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(apiMock.updateSystemSettings).toHaveBeenCalledTimes(1)
    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      general: expect.objectContaining({ max_concurrent_tests: 12 }),
    }))
    expect(maxConcurrentInput.matches(':disabled')).toBe(true)
    expect(findButton('Discard Changes')?.disabled).toBe(true)
    expect(findButton('Reset All Settings to Defaults')?.disabled).toBe(true)
    expect(resetConfirm.disabled).toBe(true)

    await act(async () => {
      resolveUpdate?.()
    })
    await flushPromises()

    expect(apiMock.updateSystemSettings).toHaveBeenCalledTimes(1)
    expect(maxConcurrentInput.matches(':disabled')).toBe(false)
    expect(maxConcurrentInput.value).toBe('12')
    expect(container.textContent).toContain('Settings saved.')
  })

  it('focuses the Reservations tab with guidance when the backend rejects a capacity save', async () => {
    apiMock.updateSystemSettings.mockRejectedValue(new ApiError('capacity_planning update rejected: approved timeslot demand exceeds the configured envelope', 400))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    const maxConcurrentInput = findSettingInput(generalSection, 'Max Concurrent Tests')
    expect(maxConcurrentInput).toBeTruthy()
    if (!maxConcurrentInput) return
    await setFieldValue(maxConcurrentInput, '12')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(container.querySelector('#settings-section-capacity')?.hasAttribute('hidden')).toBe(false)
    expect(container.querySelector('#settings-capacity-panel-reservations')?.hasAttribute('hidden')).toBe(false)
    expect(container.textContent).toContain('Approved capacity timeslots reserve part of the envelope')
  })

  it('keeps the draft and offers reload recovery after a stale If-Match save', async () => {
    apiMock.updateSystemSettings.mockRejectedValue(new ApiError('system settings changed concurrently; refresh and retry', 412))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    const maxConcurrentInput = findSettingInput(generalSection, 'Max Concurrent Tests')
    expect(maxConcurrentInput).toBeTruthy()
    if (!maxConcurrentInput) return
    await setFieldValue(maxConcurrentInput, '12')

    const saveButton = findButton('Save pending settings')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(container.textContent).toContain('Settings changed in another session. Reload settings and re-apply your edits.')
    expect(findButton('Reload Settings')).toBeTruthy()
    expect((maxConcurrentInput as HTMLInputElement).value).toBe('12')
    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      revision: `ss-${'a'.repeat(64)}`,
      general: expect.objectContaining({ max_concurrent_tests: 12 }),
    }))
  })

  it('keeps the draft and loaded revision when a reset loses its concurrency race', async () => {
    apiMock.updateSystemSettings.mockRejectedValue(new ApiError('system settings changed concurrently; refresh and retry', 412))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')
    expect(generalSection).toBeTruthy()
    if (!generalSection) return
    const maxConcurrentInput = findSettingInput(generalSection, 'Max Concurrent Tests')
    expect(maxConcurrentInput).toBeTruthy()
    if (!maxConcurrentInput) return
    await setFieldValue(maxConcurrentInput, '12')

    const resetButton = findButton('Reset All Settings to Defaults')
    expect(resetButton).toBeTruthy()
    if (!resetButton) return
    await act(async () => resetButton.click())
    const dialog = container.querySelector('[role="dialog"]')
    const confirm = Array.from(dialog?.querySelectorAll('button') || []).find(button => button.textContent === 'Reset All Settings')
    expect(confirm).toBeTruthy()
    await act(async () => confirm?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    expect((maxConcurrentInput as HTMLInputElement).value).toBe('12')
    expect(container.textContent).toContain('Settings changed in another session. Reload settings and re-apply your edits.')
    expect(findButton('Reload Settings')).toBeTruthy()
    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      revision: `ss-${'a'.repeat(64)}`,
      general: expect.objectContaining({ max_concurrent_tests: 10 }),
    }))
  })

  it('focuses the requested capacity subsection from a stored deep link', async () => {
    window.localStorage.setItem('apexload.settings.focusSection', 'capacity')
    window.localStorage.setItem('apexload.settings.focusSubsection', 'reservations')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    expect(container.querySelector('#settings-section-capacity')?.hasAttribute('hidden')).toBe(false)
    expect(container.querySelector('#settings-capacity-panel-reservations')?.hasAttribute('hidden')).toBe(false)
    expect(window.localStorage.getItem('apexload.settings.focusSection')).toBeNull()
    expect(window.localStorage.getItem('apexload.settings.focusSubsection')).toBeNull()
  })

  it('renders the project catalog from the domain-scoped context instead of listing every project', async () => {
    // App provides ProjectContext already filtered to the active domain. Reading
    // it here is what keeps the Settings catalog in step with the domain picker;
    // fetching independently is how it used to show every project in the install.
    seedProjectCatalog([
      { id: 'project-1', name: 'Customer Portal', domain_id: 'default', created_at: '', updated_at: '' },
      { id: 'project-2', name: 'Retail Checkout', domain_id: 'default', created_at: '', updated_at: '' },
    ])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPageDomainHarness />)
    })
    await flushPromises()

    const projectSection = container.querySelector('#settings-section-projects')
    expect(projectSection).toBeTruthy()
    const cards = Array.from(projectSection?.querySelectorAll('.settings-app-card') || [])
    expect(cards.map(card => card.querySelector('span')?.textContent)).toEqual([
      'Customer Portal',
      'Retail Checkout',
    ])
    // The catalog cannot show an out-of-scope project because it never asks for one.
    expect(projectApiMock.listProjects).not.toHaveBeenCalled()
  })

  it('shows the active workspace scope as a breadcrumb in the page header', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPageDomainHarness />)
    })
    await flushPromises()

    const breadcrumb = container.querySelector('[data-testid="settings-scope-breadcrumb"]')
    expect(breadcrumb).toBeTruthy()
    const text = breadcrumb?.textContent || ''
    expect(text).toContain(defaultDomain.name)
    expect(text).toContain('Checkout')
  })

  it('routes Grafana validation issues and Review links directly to the Grafana destination', async () => {
    const onDestinationChange = vi.fn()
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="grafana" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()

    const grafanaPanel = container.querySelector('#settings-integrations-panel-grafana')
    expect(grafanaPanel).toBeTruthy()
    const toggle = findSettingInput(grafanaPanel!, 'Enable Grafana proxy') as HTMLInputElement
    await act(async () => { toggle.click() })

    const marked = Array.from(container.querySelectorAll('nav[aria-label="Settings sections"] .settings-nav-issue-count'))
    expect(marked.map(badge => badge.parentElement?.textContent?.replace(badge.textContent || '', ''))).toEqual(['Grafana'])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()

    const errorsBlock = container.querySelector('.settings-errors')
    expect(errorsBlock?.textContent).toContain('1 issue in Grafana')
    const reviewButton = Array.from(errorsBlock?.querySelectorAll('button') || []).find(button => button.textContent === 'Review') as HTMLButtonElement | undefined
    expect(reviewButton).toBeTruthy()
    await act(async () => { reviewButton?.click() })
    expect(onDestinationChange).toHaveBeenCalledWith('grafana', undefined, { preserveDraft: true })
  })

  it('blocks Plan Retention and Apply Retention while archive retention has unsaved edits', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (next) => next)
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="retention" />)
    })
    await flushPromises()

    const retentionPanel = container.querySelector('#settings-capacity-panel-retention')!
    const planButton = () => findButton('Plan Retention')!
    const applyButton = () => findButton('Apply Retention')!

    await act(async () => { planButton().click() })
    await flushPromises()
    expect(applyButton().disabled).toBe(false)

    const daysInput = findSettingInput(retentionPanel, 'Default Retention Days')!
    await setFieldValue(daysInput, '90')
    expect(planButton().disabled).toBe(true)
    expect(applyButton().disabled).toBe(true)
    expect(retentionPanel.textContent).toContain('Save pending archive retention changes before previewing or applying a cleanup plan.')

    await act(async () => { findButton('Save pending settings')?.click() })
    await flushPromises()
    expect(planButton().disabled).toBe(false)
  })

  it('clears a retention plan once the saved policy changes, and re-plans in the Apply confirmation', async () => {
    apiMock.updateSystemSettings.mockImplementation(async (next) => next)
    const planWith = (count: number) => ({
      generated_at: '2026-05-18T12:00:00Z',
      dry_run: true,
      candidates: Array.from({ length: count }, (_, index) => ({
        test_id: `run-${index}`, project_id: 'project-1', release_id: 'rel-1', run_status: 'COMPLETE', archive_path: `/tmp/run-${index}`,
        policy_name: 'default', artifact_type: 'bundle', compliance_class: 'standard', reason: 'expired_by_policy', retention_days: 7,
        completed_at: '2026-03-01T12:00:00Z', expired_at: '2026-03-08T12:00:00Z',
      })),
      summary: { candidate_count: count, pruned_count: 0, failed_count: 0 },
    })
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="retention" />)
    })
    await flushPromises()

    const retentionPanel = container.querySelector('#settings-capacity-panel-retention')!
    const planButton = () => findButton('Plan Retention')!
    const applyButton = () => Array.from(retentionPanel.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Apply Retention')!
    const dialog = () => document.body.querySelector('[role="dialog"]')
    const dialogText = () => (dialog()?.textContent || '').replace(/\s+/g, ' ')
    const confirmButton = () => Array.from(dialog()!.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Apply Retention')!

    // Planned under the saved 45-day policy.
    await act(async () => { planButton().click() })
    await flushPromises()
    expect(applyButton().disabled).toBe(false)

    // Saving a 7-day policy makes that plan meaningless: the server's apply re-plans from the saved policy.
    await setFieldValue(findSettingInput(retentionPanel, 'Default Retention Days')!, '7')
    await act(async () => { findButton('Save pending settings')?.click() })
    await flushPromises()
    expect(apiMock.updateSystemSettings).toHaveBeenCalledWith(expect.objectContaining({
      archive_retention: expect.objectContaining({ default_retention_days: 7 }),
    }))
    expect(applyButton().disabled).toBe(true)
    expect(retentionPanel.textContent).toContain('The saved retention policy changed after the last plan.')
    expect(retentionPanel.textContent).not.toContain('Retention plan found 1 prune candidate.')
    expect(retentionPanel.textContent).not.toContain('run-expired')

    apiMock.planArchiveRetention.mockResolvedValueOnce(planWith(2))
    await act(async () => { planButton().click() })
    await flushPromises()
    expect(applyButton().disabled).toBe(false)
    expect(retentionPanel.textContent).not.toContain('The saved retention policy changed after the last plan.')

    // The confirmation asks the server again and shows the count Apply will act on.
    apiMock.planArchiveRetention.mockResolvedValueOnce(planWith(3))
    await act(async () => { applyButton().click() })
    await flushPromises()
    expect(apiMock.planArchiveRetention).toHaveBeenCalledTimes(3)
    expect(dialogText()).toContain('The plan changed since the last preview (2 before, 3 now).')
    expect(dialogText()).toContain('This will permanently remove 3 archives.')
    expect(confirmButton().disabled).toBe(false)
    await act(async () => { confirmButton().click() })
    await flushPromises()
    expect(apiMock.applyArchiveRetention).toHaveBeenCalledTimes(1)
    expect(dialog()).toBeNull()
  })

  it('sends the confirmed plan fingerprint and shows the new plan when the controller refuses a changed one', async () => {
    const planWith = (count: number, fingerprint: string) => ({
      generated_at: '2026-05-18T12:00:00Z',
      dry_run: true,
      candidates: Array.from({ length: count }, (_, index) => ({
        test_id: `run-${index}`, project_id: 'project-1', release_id: 'rel-1', run_status: 'COMPLETE', archive_path: `/tmp/run-${index}`,
        policy_name: 'default', artifact_type: 'bundle', compliance_class: 'standard', reason: 'expired_by_policy', retention_days: 7,
        completed_at: '2026-03-01T12:00:00Z', expired_at: '2026-03-08T12:00:00Z',
      })),
      summary: { candidate_count: count, pruned_count: 0, failed_count: 0 },
      plan_fingerprint: fingerprint,
    })
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="retention" />)
    })
    await flushPromises()
    const retentionPanel = container.querySelector('#settings-capacity-panel-retention')!
    const applyButton = () => Array.from(retentionPanel.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Apply Retention')!
    const dialog = () => document.body.querySelector('[role="dialog"]')
    const confirmButton = () => Array.from(dialog()!.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Apply Retention')!

    apiMock.planArchiveRetention.mockResolvedValueOnce(planWith(2, 'fp-2'))
    await act(async () => { findButton('Plan Retention')!.click() })
    await flushPromises()
    apiMock.planArchiveRetention.mockResolvedValueOnce(planWith(3, 'fp-3'))
    await act(async () => { applyButton().click() })
    await flushPromises()

    // Another admin widened the policy between this confirmation and Confirm.
    apiMock.applyArchiveRetention.mockRejectedValueOnce(new ApiError('the retention plan changed', 409, {
      error: 'the retention plan changed since it was confirmed; review the new plan and apply again',
      code: 'retention_plan_changed',
      plan: planWith(5, 'fp-5'),
    }))
    await act(async () => { confirmButton().click() })
    await flushPromises()

    expect(apiMock.applyArchiveRetention).toHaveBeenCalledWith('fp-3')
    expect(retentionPanel.textContent).toContain('The retention plan changed since you confirmed it; nothing was pruned. It now matches 5 archives.')
    expect(retentionPanel.textContent).not.toContain('Retention apply pruned')
  })

  it('withholds Apply in the retention confirmation while it re-checks, and when nothing matches any more', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="retention" />)
    })
    await flushPromises()
    const retentionPanel = container.querySelector('#settings-capacity-panel-retention')!
    const applyButton = () => Array.from(retentionPanel.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Apply Retention')!
    const dialog = () => document.body.querySelector('[role="dialog"]')
    const confirmButton = () => Array.from(dialog()!.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Apply Retention')!

    await act(async () => { findButton('Plan Retention')!.click() })
    await flushPromises()
    let answer: (value: unknown) => void = () => {}
    apiMock.planArchiveRetention.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    await act(async () => { applyButton().click() })
    expect(dialog()?.textContent).toContain('Re-checking which archives the saved retention policy would remove')
    expect(confirmButton().disabled).toBe(true)

    await act(async () => { answer({ generated_at: '', dry_run: true, candidates: [], summary: { candidate_count: 0, pruned_count: 0, failed_count: 0 } }) })
    await flushPromises()
    expect(dialog()?.textContent).toContain('The saved retention policy no longer matches any archives. Nothing will be removed.')
    expect(confirmButton().disabled).toBe(true)
    await act(async () => { findButton('Cancel')!.click() })
    expect(apiMock.applyArchiveRetention).not.toHaveBeenCalled()
  })

  it('handles null retention candidate arrays cleanly across plan and 409 retention_plan_changed responses', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="retention" />)
    })
    await flushPromises()
    const retentionPanel = container.querySelector('#settings-capacity-panel-retention')!
    const applyButton = () => Array.from(retentionPanel.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Apply Retention')!
    const dialog = () => document.body.querySelector('[role="dialog"]')
    const confirmButton = () => Array.from(dialog()!.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Apply Retention')!

    // Disabled/empty plans with candidates: null must not crash SettingsPage.
    apiMock.planArchiveRetention.mockResolvedValueOnce({
      generated_at: '2026-05-18T12:00:00Z',
      dry_run: true,
      candidates: null as unknown as [],
      summary: { candidate_count: 0, pruned_count: 0, failed_count: 0 },
      plan_fingerprint: 'fp-empty',
    })
    await act(async () => { findButton('Plan Retention')!.click() })
    await flushPromises()
    expect(retentionPanel.textContent).toContain('Retention plan found 0 prune candidates.')
    expect(applyButton().disabled).toBe(true)

    // Non-empty plan -> confirm -> server disables retention concurrently -> 409 retention_plan_changed with candidates: null.
    const oneCandidatePlan = {
      generated_at: '2026-05-18T12:00:00Z',
      dry_run: true,
      candidates: [{
        test_id: 'run-0', project_id: 'project-1', release_id: 'rel-1', run_status: 'COMPLETE', archive_path: '/tmp/run-0',
        policy_name: 'default', artifact_type: 'bundle', compliance_class: 'standard', reason: 'expired_by_policy', retention_days: 7,
        completed_at: '2026-03-01T12:00:00Z', expired_at: '2026-03-08T12:00:00Z',
      }],
      summary: { candidate_count: 1, pruned_count: 0, failed_count: 0 },
      plan_fingerprint: 'fp-1',
    }
    apiMock.planArchiveRetention.mockResolvedValueOnce(oneCandidatePlan)
    await act(async () => { findButton('Plan Retention')!.click() })
    await flushPromises()
    apiMock.planArchiveRetention.mockResolvedValueOnce(oneCandidatePlan)
    await act(async () => { applyButton().click() })
    await flushPromises()

    apiMock.applyArchiveRetention.mockRejectedValueOnce(new ApiError('the retention plan changed', 409, {
      error: 'the retention plan changed since it was confirmed; review the new plan and apply again',
      code: 'retention_plan_changed',
      plan: {
        generated_at: '2026-05-18T12:00:00Z',
        dry_run: true,
        candidates: null as unknown as [],
        summary: { candidate_count: 0, pruned_count: 0, failed_count: 0 },
        plan_fingerprint: 'fp-disabled',
      },
    }))
    await act(async () => { confirmButton().click() })
    await flushPromises()
    expect(retentionPanel.textContent).toContain('The retention plan changed since you confirmed it; nothing was pruned. It now matches 0 archives. Review it and apply again.')
    expect(applyButton().disabled).toBe(true)
  })

  it('names the issues that block Save after switching Access Control Mode to Native OIDC', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="authentication" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const authPanel = container.querySelector('#settings-general-panel-authentication')!
    await setFieldValue(findSettingSelect(authPanel, 'Access Control Mode')!, 'oidc')
    await flushPromises()

    expect(findButton('Save pending settings')!.disabled).toBe(true)
    expect(findButton('Save deployment changes')!.disabled).toBe(true)
    // The fields the mode switch invalidated were never edited: the banner names them at once.
    expect(container.querySelector('.settings-errors')?.textContent).toContain('OIDC auth requires an issuer URL.')
    expect(container.querySelector('.settings-errors')?.textContent).toContain('OIDC auth requires a client ID.')
    // Inline errors still wait for the operator to reach each field.
    expect(authPanel.querySelectorAll('.settings-field-error')).toHaveLength(0)
  })

  it('says Save is blocked while the only issue is in a field still being edited, and shows it on request', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="prometheus" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const promPanel = container.querySelector('#settings-integrations-panel-prometheus')!
    const urlInput = promPanel.querySelector<HTMLInputElement>('input[aria-label="Prometheus server URL"]')!
    await act(async () => {
      const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
      descriptor?.set?.call(urlInput, 'ftp://bad.example.test')
      urlInput.dispatchEvent(new Event('input', { bubbles: true }))
      urlInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(findButton('Save pending settings')!.disabled).toBe(true)
    // Not shouted while typing, but Save is not blocked silently either.
    expect(container.querySelector('.settings-errors')).toBeNull()
    expect(container.textContent).toContain('Save is blocked by 1 issue on this page.')
    await act(async () => { findButton('Show issues')!.click() })
    expect(urlInput.getAttribute('aria-invalid')).toBe('true')
    expect(container.querySelector('.settings-errors')?.textContent).toMatch(/Prometheus server URL/i)
    expect(container.textContent).not.toContain('Save is blocked by')
  })

  it('reports accurate topbar save status and isolates Reset All Settings in a danger zone', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="preferences" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(document.querySelector('[data-testid="settings-topbar"]')?.textContent).toContain('Saves in this browser')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="elk-capture" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(document.querySelector('[data-testid="settings-topbar"]')?.textContent).toContain('Saves in panel')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="roles" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const topbarText = document.querySelector('[data-testid="settings-topbar"]')?.textContent || ''
    expect(topbarText).toContain('Access')
    expect(topbarText).toContain('Read-only overview')
    expect(apiMock.getAuthPolicy).toHaveBeenCalledTimes(1)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const dangerZone = container.querySelector('section[aria-label="Deployment factory reset"]') as HTMLElement | null
    expect(dangerZone).toBeTruthy()
    expect(dangerZone?.hidden).toBe(false)
    await act(async () => { findButton('Reset All Settings to Defaults')?.click() })
    const dialog = document.body.querySelector('[role="dialog"]')
    expect(dialog?.textContent).toContain('Controller & runtime')
    expect(dialog?.textContent).toContain('Alert & stop policies')
    expect(dialog?.textContent).toContain('Platform integrations')
    expect(dialog?.textContent).toContain('AI agent')
  })

  it('resolves requestSettingsFocus integrations default to federation when router navigation is active (including StrictMode)', async () => {
    window.localStorage.setItem('apexload.settings.focusSection', 'integrations')
    function StrictHarness() {
      const [dest, setDest] = useState<string | undefined>(undefined)
      return (
        <SettingsPage
          theme="dark"
          onThemeChange={vi.fn()}
          destinationId={dest}
          onDestinationChange={(next) => setDest(next)}
        />
      )
    }
    await act(async () => {
      renderWithSettingsTopbar(root, <StrictMode><StrictHarness /></StrictMode>)
    })
    await flushPromises()
    expect(container.querySelector('#settings-destination-title')?.textContent).toBe('Library federation')
    expect(window.localStorage.getItem('apexload.settings.focusSection')).toBeNull()
  })

  it('badges only the owning capacity/retention destination and not Infrastructure resource links', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="retention" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const daysInput = findSettingInput(container.querySelector('#settings-capacity-panel-retention')!, 'Default Retention Days')!
    await setFieldValue(daysInput, '')
    const marked = Array.from(container.querySelectorAll('nav[aria-label="Settings sections"] .settings-nav-issue-count'))
    expect(marked.map(badge => badge.parentElement?.textContent?.replace(badge.textContent || '', ''))).toEqual(['Archive & HAR retention'])
  })

  it('says beside both retention settings that device files are deleted with retention off, and takes -1', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="retention" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const panel = container.querySelector('#settings-capacity-panel-retention')!
    const description = (label: string) => document.getElementById(panel.querySelector(`[aria-label="${label}"]`)!.getAttribute('aria-describedby')!.split(' ')[0])!.textContent
    expect(description('Retention Enabled')).toContain('deleted after Device evidence retention days even when it is off')
    expect(description('Device evidence retention days')).toContain('even when Retention Enabled is off')
    expect(description('Device evidence retention days')).toContain('compliance policy')
    const daysInput = panel.querySelector<HTMLInputElement>('[aria-label="Device evidence retention days"]')!
    // The numeric keypad of an iPhone or iPad has no minus sign.
    expect(daysInput.inputMode || daysInput.getAttribute('inputmode')).toBe('text')
    await setFieldValue(daysInput, '-1')
    expect(container.querySelector('.settings-nav-issue-count')).toBeNull()
    // The text keyboard also allows text that reads as a number, or as none.
    for (const [text, refused] of [['-2', true], ['1e2', false], ['-0', true], [' 7 ', false], ['1.5', true], ['7 days', true]] as const) {
      await setFieldValue(daysInput, text)
      expect([text, container.querySelector('.settings-nav-issue-count') !== null]).toEqual([text, refused])
    }
  })

  it('retains system-settings across Review while still enforcing dirty conditional child guards', async () => {
    apiMock.getSystemSettings.mockResolvedValue({
      revision: `ss-${'b'.repeat(64)}`,
      general: { api_endpoint: '127.0.0.1:8080', max_concurrent_tests: 10, metrics_interval_seconds: 2 },
      thresholds: { max_error_rate_pct: 5, max_p99_latency_ms: -5 },
      capacity_planning: { headroom_pct: 10, generator: { cpu_cores: 4, memory_mb: 8192, network_mbps: 1000, max_vusers: 2500 }, availability: { source: 'configured', configured_available_generators: 2 }, reservations: [] },
      archive_retention: { enabled: false, default_retention_days: 30, har_retention_days: 7 },
      schedule_defaults: { timezone: 'UTC', approval_policy: 'auto', missed_run_policy: 'skip' },
      auth: { mode: 'dev', allow_bearer_tokens: false, user_header: 'X-Auth-Request-User', name_header: 'X-Auth-Request-Name', email_header: 'X-Auth-Request-Email', roles_header: 'X-APEXLoad-Roles', project_roles_header: 'X-APEXLoad-Project-Roles' },
      github: { enabled: false, default_branch: 'main', default_sync_directory: 'scripts', path_template: '', allowed_repos: [] },
      prometheus: { enabled: false, base_url: '', timeout_seconds: 10, bearer_token_env_var: '', allow_label_values: false },
      opensearch: { enabled: false, base_url: '', timeout_seconds: 10 },
      grafana: { enabled: false, base_url: '', service_account_token_env_var: '', timeout_seconds: 10 },
      powerbi: { enabled: false, timeout_seconds: 30 },
      notifications: { webhooks: [] },
      client_app: { availability: 'disabled' },
      client_downloads: { enabled: true },
      script_imports: { allow_source_secret_migration: false, allow_retained_credential_transport_edits: false },
    })
    function ChildGuardDriver({ dirty }: { dirty: boolean }) {
      const register = useContext(NavigationGuardRegisterContext)
      useEffect(() => register({
        id: 'analysis-panel-guard',
        label: 'Project analysis settings',
        isDirty: () => dirty,
        save: () => false,
        discard: () => undefined,
      }, dirty), [dirty, register])
      return null
    }
    function ReviewHarness() {
      const [dest, setDest] = useState('platform')
      const [childDirty, setChildDirty] = useState(true)
      const { runGuarded } = useNavigationGuardRunner()
      return (
        <>
          <button type="button" onClick={() => setChildDirty(false)}>Clear child</button>
          <ChildGuardDriver dirty={childDirty} />
          <SettingsPage
            theme="dark"
            onThemeChange={vi.fn()}
            destinationId={dest}
            onDestinationChange={(next, _ctrl, options) => {
              commitGuardedNavigation(
                runGuarded,
                () => setDest(next),
                undefined,
                options?.preserveDraft ? ['system-settings'] : undefined,
              )
            }}
          />
        </>
      )
    }
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <ReviewHarness />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    const maxInput = findSettingInput(container.querySelector('#settings-section-general')!, 'Max Concurrent Tests')!
    await setFieldValue(maxInput, '15')
    const reviewBtn = Array.from(container.querySelectorAll('.settings-errors button')).find(b => b.textContent === 'Review') as HTMLButtonElement | undefined
    expect(reviewBtn).toBeTruthy()
    await act(async () => { reviewBtn?.click() })
    expect(document.body.querySelector('.unsaved-changes-modal')).toBeTruthy()
    expect(container.querySelector('#settings-section-thresholds')?.hasAttribute('hidden')).toBe(true)
    await act(async () => {
      const keepBtn = Array.from(document.body.querySelectorAll('.unsaved-changes-modal button')).find(b => b.textContent === 'Keep editing') as HTMLButtonElement | undefined
      keepBtn?.click()
    })
    await act(async () => { findButton('Clear child')?.click() })
    await act(async () => { reviewBtn?.click() })
    expect(document.body.querySelector('.unsaved-changes-modal')).toBeNull()
    expect(container.querySelector('#settings-section-thresholds')?.hasAttribute('hidden')).toBe(false)
    expect(findSettingInput(container.querySelector('#settings-section-general')!, 'Max Concurrent Tests')?.value).toBe('15')
  })

  it('uses controlled resourceId prop over stale window.location.hash during destination switches', async () => {
    fleetApiMock.listFleetPools.mockResolvedValue({
      fleet_pools: [
        {
          id: 'pool-1',
          name: 'US East Pool',
          cloud_provider: 'aws',
          status: 'active',
          created_at: '2026-05-18T12:00:00Z',
          updated_at: '2026-05-18T12:00:00Z',
        },
        {
          id: 'pool-9',
          name: 'Cloud Burst Pool',
          cloud_provider: 'aks',
          status: 'active',
          created_at: '2026-05-18T12:00:00Z',
          updated_at: '2026-05-18T12:00:00Z',
        },
      ],
      count: 2,
    })
    window.location.hash = '#/settings?setting=clusters&resourceId=cluster-1'
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="dashboards" resourceId="dash-1" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(container.querySelector('#settings-integrations-panel-dashboards')?.textContent).toContain('Selected dashboard: dash-1')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="grafana" resourceId="dash-1" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(container.querySelector('#settings-integrations-panel-dashboards')?.textContent).not.toContain('Selected dashboard:')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="pools" resourceId="pool-9" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const editor = container.querySelector('.settings-resource-editor')
    const dashboardsPanel = container.querySelector('#settings-integrations-panel-dashboards')
    expect(editor?.textContent).toContain('Selected resource: pool-9')
    expect(editor?.textContent).toContain('Cloud Burst Pool')
    expect(editor?.textContent).not.toContain('cluster-1')
    expect(dashboardsPanel?.textContent).not.toContain('Selected dashboard:')
    expect(dashboardsPanel?.textContent).not.toContain('pool-9')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="allocation" resourceId="pool-1" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect((container.querySelector('.settings-resource-editor select') as HTMLSelectElement).value).toBe('pool-1')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="allocation" resourceId="pool-9" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect((container.querySelector('.settings-resource-editor select') as HTMLSelectElement).value).toBe('pool-9')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="allocation" resourceId={undefined} onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect((container.querySelector('.settings-resource-editor select') as HTMLSelectElement).value).toBe('')
    window.location.hash = ''
  })

  it('does not flash-mount stale localStorage subsection panels on Render 1 in routed mode', async () => {
    const requestedUrls: string[] = []
    vi.stubGlobal('fetch', vi.fn(async (input: unknown) => {
      const url = typeof input === 'string' ? input : String((input as { url?: string })?.url ?? input)
      requestedUrls.push(url)
      const body = url.includes('/system/entitlements/usage')
        ? { concurrent_tests: { used: 0, limit: 10 }, protocol_bundles: [], service_accounts: 0, projects: 0, limits: [] }
        : url.includes('/system/entitlements')
          ? { edition: 'enterprise', limits: { max_concurrent_tests: 10 }, protocol_bundles: { count: 0, bundles: [] } }
          : url.includes('/analysis-settings')
            ? {
                project_id: 'project-1',
                settings: {
                  revision: 'r1',
                  root_cause: { enabled: false, present: false, auto_analyze: false, auto_enrich: false },
                  business_keys: { enabled: false },
                },
                forced_by_env: {
                  root_cause: { enabled: false, present: false, auto_analyze: false, auto_enrich: false },
                  business_keys: { enabled: false },
                },
              }
            : {}
      return {
        ok: true,
        status: 200,
        statusText: 'OK',
        headers: new Headers({ 'content-type': 'application/json' }),
        json: async () => body,
        text: async () => JSON.stringify(body),
      } as unknown as Response
    }))
    try {
      window.localStorage.setItem('apexload.settings.generalSubsection', JSON.stringify('usage'))
      window.localStorage.setItem('apexload.settings.integrationSubsection', JSON.stringify('elk-capture'))
      window.localStorage.setItem('apexload.settings.projectSubsection', JSON.stringify('analysis'))

      await act(async () => {
        renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
      })
      await flushPromises()
      expect(container.querySelector('[data-testid="entitlement-headroom"]')).toBeNull()
      expect(container.querySelector('[aria-label="Elastic test capture settings"]')).toBeNull()
      expect(container.querySelector('#settings-projects-panel-analysis')?.childElementCount).toBe(0)
      expect(requestedUrls.filter(url => url.includes('/system/entitlements') || url.includes('/analysis-settings') || url.includes('/elk-connections'))).toEqual([])

      requestedUrls.length = 0
      await act(async () => {
        root.unmount()
      })
      root = createRoot(container)
      window.localStorage.setItem('apexload.settings.generalSubsection', JSON.stringify('entitlements'))
      await act(async () => {
        renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
      })
      await flushPromises()
      expect(container.querySelector('#settings-general-panel-entitlements .pp-panel')).toBeNull()
      expect(requestedUrls.filter(url => url.includes('/system/entitlements'))).toEqual([])
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('scopes NotificationDiagnostics saved state to notifications independently of unrelated drafts and Clear Entry resets token state', async () => {
    const baseSettings = await apiMock.getSystemSettings()
    apiMock.getSystemSettings.mockResolvedValue({
      ...baseSettings,
      notifications: {
        webhooks: [
          {
            name: 'Ops Dynatrace',
            url: 'https://dt.example.com/api/v2/events/ingest',
            format: 'dynatrace',
            enabled: true,
            events: ['test_failed'],
          },
        ],
      },
    })
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="thresholds" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(container.querySelector('[data-testid="entitlement-headroom"]')).toBeNull()
    expect(container.querySelector('#settings-general-panel-entitlements .pp-panel')).toBeNull()

    const p99 = findSettingInput(container.querySelector('#settings-section-thresholds')!, 'Max Response Time (P99 ms)')!
    await setFieldValue(p99, '500')
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="notifications" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const notificationsPanel = container.querySelector('#settings-integrations-panel-notifications')!
    const sendTestBtn = () => Array.from(notificationsPanel.querySelectorAll('button')).find(b => b.textContent === 'Send test to saved destination') as HTMLButtonElement
    expect(sendTestBtn().disabled).toBe(false)

    const tokenInput = notificationsPanel.querySelector('input[type="password"]') as HTMLInputElement
    await setFieldValue(tokenInput, 'dt0c01.temp')
    expect(sendTestBtn().disabled).toBe(true)

    const clearBtn = Array.from(notificationsPanel.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Clear Entry') as HTMLButtonElement
    expect(clearBtn).toBeTruthy()
    await act(async () => { clearBtn.click() })
    expect(sendTestBtn().disabled).toBe(false)

    const webhookName = notificationsPanel.querySelector('input[value="Ops Dynatrace"]') as HTMLInputElement
    await setFieldValue(webhookName, 'Ops Dynatrace Edited')
    expect(sendTestBtn().disabled).toBe(true)
  })

  it('guards legacy subtab switches against dirty ProjectAnalysisSettingsPanel drafts', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: unknown) => {
      const url = typeof input === 'string' ? input : String((input as { url?: string })?.url ?? input)
      const body = url.includes('/analysis-settings')
        ? {
            project_id: 'project-1',
            settings: {
              revision: 'r1',
              root_cause: { enabled: false, present: false, auto_analyze: false, auto_enrich: false },
              business_keys: { enabled: false },
            },
            forced_by_env: {
              root_cause: { enabled: false, present: false, auto_analyze: false, auto_enrich: false },
              business_keys: { enabled: false },
            },
          }
        : {}
      return {
        ok: true,
        status: 200,
        statusText: 'OK',
        headers: new Headers({ 'content-type': 'application/json' }),
        json: async () => body,
        text: async () => JSON.stringify(body),
      } as unknown as Response
    }))
    try {
      await act(async () => {
        renderWithSettingsTopbar(
          root,
          <NavigationGuardProvider>
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </NavigationGuardProvider>,
        )
      })
      await flushPromises()

      await selectTopLevelSettingsTab('Projects & compliance')
      const projectsSection = container.querySelector('#settings-section-projects')!
      await selectSettingsSubnav(projectsSection, 'Analysis')
      await flushPromises()

      const analysisCheckbox = container.querySelector('#settings-projects-panel-analysis input[type="checkbox"]') as HTMLInputElement | null
      expect(analysisCheckbox).toBeTruthy()
      await act(async () => { analysisCheckbox!.click() })
      const limitsTab = findSettingsSubnavButton(projectsSection, 'Limits')!
      await act(async () => { limitsTab.click() })
      expect(document.body.querySelector('.unsaved-changes-modal')).not.toBeNull()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('scopes ConnectionDiagnostics saved state to each provider independently', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="thresholds" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const p99 = findSettingInput(container.querySelector('#settings-section-thresholds')!, 'Max Response Time (P99 ms)')!
    await setFieldValue(p99, '500')
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="grafana" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const grafanaPanel = container.querySelector('#settings-integrations-panel-grafana')!
    const testBtn = () => Array.from(grafanaPanel.querySelectorAll('button')).find(b => b.textContent === 'Test saved connection') as HTMLButtonElement
    expect(testBtn().disabled).toBe(false)
    const grafanaUrl = findSettingInput(grafanaPanel, 'Grafana server URL')!
    await setFieldValue(grafanaUrl, 'https://changed.example.test')
    expect(testBtn().disabled).toBe(true)
  })

  it('defaults bare #/settings to projects for Project Admins, collapses deployment groups, and shows contextual read-only notices only on deployment views', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: 'System governance.',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system', allowed: false },
            { id: 'manage_domains', label: 'Manage domains', allowed: false },
            { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'project' },
          ],
        },
      ],
    })
    const onDestinationChange = vi.fn()
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()
    await flushPromises()
    expect(onDestinationChange).toHaveBeenCalledWith('projects', undefined, { preserveDraft: true, replace: true })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="projects" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()
    const nav = container.querySelector('#settings-task-navigation')!
    const navGroupHeadings = Array.from(nav.querySelectorAll(':scope > div > h3')).map(node => node.textContent)
    expect(navGroupHeadings).not.toContain('Access & Security')
    expect(navGroupHeadings).not.toContain('Test Data')
    expect(nav.querySelector('.settings-nav-related')?.textContent).toContain('Access & Security')
    expect(nav.querySelector('.settings-nav-related')?.textContent).toContain('Shared assets')
    const readonlyDetails = nav.querySelector<HTMLDetailsElement>('details.settings-readonly-groups')
    expect(readonlyDetails).toBeTruthy()
    expect(readonlyDetails?.open).toBe(false)
    expect(container.textContent).not.toContain('Read-only view: Current session can view deployment settings')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="preferences" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()
    expect(container.textContent).not.toContain('Read-only view: Current session can view deployment settings')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()
    expect(container.querySelector<HTMLDetailsElement>('details.settings-readonly-groups')?.open).toBe(true)
    expect(container.querySelector('.settings-main [role="status"]')?.textContent).toContain(
      'Read-only view: Current session can view deployment settings but cannot save global configuration changes.',
    )
  })

  it('gates People and Domain feature policy in AccessNavigation, forwards accessCounts, prefers onOpenServiceAccounts, and renders Return to Settings only from returnTo', async () => {
    let resolveInitialAccess!: (value: Awaited<ReturnType<typeof apiMock.getAuthEffectiveAccess>>) => void
    const pendingEffectiveAccess = new Promise<Awaited<ReturnType<typeof apiMock.getAuthEffectiveAccess>>>(resolve => {
      resolveInitialAccess = resolve
    })
    apiMock.getAuthEffectiveAccess.mockReturnValueOnce(pendingEffectiveAccess)
    const onDestinationChange = vi.fn()
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          theme="dark"
          onThemeChange={vi.fn()}
          destinationId="redaction"
          onDestinationChange={onDestinationChange}
          accessCounts={{ users: 12, accounts: 3, reviewAttention: 2 }}
        />,
      )
    })
    // While effective access is loading, People links must not flash visible.
    const loadingAccessNav = container.querySelector('nav[aria-label="Access administration"]')!
    expect(loadingAccessNav.textContent).not.toContain('Users')
    expect(loadingAccessNav.textContent).not.toContain('Domain feature policy')

    await act(async () => {
      resolveInitialAccess({
        enabled: true,
        authenticated: true,
        project_id: 'project-1',
        resources: [
          {
            id: 'system_configuration',
            name: 'System Configuration',
            description: 'System governance.',
            operations: [
              { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
              { id: 'manage_system', label: 'Manage system', allowed: false },
              { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'project' },
            ],
          },
          {
            id: 'identity_and_audit',
            name: 'Identity, Service Accounts, and Audit',
            description: 'Users.',
            operations: [
              { id: 'manage_users', label: 'Manage users', allowed: true, grant_source: 'global' },
              { id: 'manage_service_accounts', label: 'Manage service accounts', allowed: true, grant_source: 'global' },
              { id: 'view_user_activity', label: 'View user activity', allowed: true, grant_source: 'global' },
            ],
          },
        ],
      })
    })
    await flushPromises()
    await flushPromises()
    const accessNav = container.querySelector('nav[aria-label="Access administration"]')!
    expect(accessNav.textContent).toContain('Users')
    expect(accessNav.textContent).toContain('12')
    expect(accessNav.textContent).toContain('3')
    expect(accessNav.textContent).toContain('2')
    expect(accessNav.textContent).not.toContain('Domain feature policy')
    // Without an originating returnTo hash, no spurious Return to Settings control appears.
    expect(findButton('Return to Settings')).toBeUndefined()
    expect(Array.from(container.querySelectorAll('a')).find(link => link.textContent?.trim() === 'Return to Settings')).toBeUndefined()

    // With returnTo from Settings, an explicit Return to Settings link is offered.
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          theme="dark"
          onThemeChange={vi.fn()}
          destinationId="redaction"
          returnTo="#/settings?setting=platform"
          onDestinationChange={onDestinationChange}
          accessCounts={{ users: 12, accounts: 3, reviewAttention: 2 }}
        />,
      )
    })
    await flushPromises()
    const returnLink = Array.from(container.querySelectorAll<HTMLAnchorElement>('a')).find(
      link => link.textContent?.trim() === 'Return to Settings',
    )
    expect(returnLink).toBeTruthy()
    expect(returnLink?.getAttribute('href')).toBe('#/settings?setting=platform')

    // Remount so System Admin effective access is loaded cleanly for Roles & access matrix.
    await act(async () => root.unmount())
    root = createRoot(container)
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: 'System governance.',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system', allowed: true, grant_source: 'global' },
          ],
        },
        {
          id: 'identity_and_audit',
          name: 'Identity, Service Accounts, and Audit',
          description: 'Service accounts.',
          operations: [
            { id: 'manage_users', label: 'Manage users', allowed: true, grant_source: 'global' },
            { id: 'manage_service_accounts', label: 'Manage service accounts', allowed: true, grant_source: 'global' },
            { id: 'view_user_activity', label: 'View user activity', allowed: true, grant_source: 'global' },
          ],
        },
      ],
    })
    const onOpenServiceAccounts = vi.fn()
    const onNavigate = vi.fn()
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          theme="dark"
          onThemeChange={vi.fn()}
          destinationId="roles"
          onNavigate={onNavigate}
          onOpenServiceAccounts={onOpenServiceAccounts}
        />,
      )
    })
    await flushPromises()
    const openAccessBtn = findButton('Manage service accounts')
    expect(openAccessBtn).toBeTruthy()
    await act(async () => openAccessBtn?.click())
    expect(onOpenServiceAccounts).toHaveBeenCalledTimes(1)
    expect(onNavigate).not.toHaveBeenCalled()

    // AccessNavigation People links on destinationId="audit" prefer authoritative currentHash over stale window hash.
    window.location.hash = '#/settings?setting=platform&projectId=stale-proj'
    try {
      await act(async () => {
        renderWithSettingsTopbar(
          root,
          <SettingsPage
            theme="dark"
            onThemeChange={vi.fn()}
            destinationId="audit"
            currentHash="#/access?setting=audit&projectId=project-2"
          />,
        )
      })
      await flushPromises()
      expect(container.querySelector('.page-header h2')?.textContent).toBe('Access')
      const usersNavLink = Array.from(container.querySelectorAll<HTMLAnchorElement>('nav[aria-label="Access administration"] a')).find(
        link => link.textContent?.trim().startsWith('Users'),
      )
      expect(usersNavLink?.getAttribute('href')).toBe('#/access?accessView=users&projectId=project-2')
      const auditReviewNavLink = Array.from(container.querySelectorAll<HTMLAnchorElement>('nav[aria-label="Access administration"] a')).find(
        link => link.textContent?.trim().startsWith('Audit & review'),
      )
      expect(auditReviewNavLink?.getAttribute('href')).toBe('#/access?accessView=events&projectId=project-2')
      expect(auditReviewNavLink?.getAttribute('aria-current')).toBe('page')
    } finally {
      window.location.hash = ''
    }
  })

  it('saves dirty ProjectPoolQuotasCard rows from Save Project Governance and hosts client render evidence in Analysis', async () => {
    const pooledProject = {
      id: 'project-pool',
      name: 'Pooled Project',
      settings: {
        max_vusers: 100,
        pool_quotas: { 'pool-east': { max_vusers: 100 } },
      },
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    projectContextMock.activeProject = pooledProject
    seedProjectCatalog([pooledProject])
    projectApiMock.updateProject.mockImplementation(async (id: string, data: { name: string; settings?: ProjectSettings }) => ({
      ...pooledProject,
      id,
      name: data.name,
      settings: data.settings,
      updated_at: '2026-05-16T00:00:00Z',
    }))
    fleetApiMock.listFleetPools.mockResolvedValue({ fleet_pools: [{ id: 'pool-east', name: 'East', status: 'active' }], count: 1 })
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      status: 200,
      statusText: 'OK',
      headers: new Headers({ 'content-type': 'application/json' }),
      json: async () => ({
        project_id: 'project-pool',
        settings: {
          revision: 'r1',
          root_cause: { enabled: false, present: false, auto_analyze: false, auto_enrich: false },
          business_keys: { enabled: false },
        },
        forced_by_env: {
          root_cause: { enabled: false, present: false, auto_analyze: false, auto_enrich: false },
          business_keys: { enabled: false },
        },
      }),
      text: async () => '{}',
    }) as unknown as Response))
    try {
      await act(async () => {
        renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
      })
      await flushPromises()
      await flushPromises()
      await selectTopLevelSettingsTab('Projects & compliance')
      const projectSection = container.querySelector('#settings-section-projects')!
      await selectSettingsSubnav(projectSection, 'Limits')
      const limitsPanel = container.querySelector('#settings-projects-panel-limits')!
      expect(limitsPanel.querySelector('input[aria-label="Client render evidence"]')).toBeNull()
      expect(findSettingInput(limitsPanel, 'Selected Project')).toBeFalsy()
      expect(limitsPanel.textContent).toContain('Active project: Pooled Project')
      expect(findButton('Rename or switch in Projects')).toBeTruthy()

      const quotaInput = limitsPanel.querySelector<HTMLInputElement>('.pp-row input[type="number"]')!
      expect(quotaInput).toBeTruthy()
      await setFieldValue(quotaInput, '250')
      const saveGovernance = findButton('Save Project Governance')!
      expect(saveGovernance.disabled).toBe(false)
      await act(async () => saveGovernance.click())
      await flushPromises()
      expect(projectApiMock.updateProject).toHaveBeenCalledWith(
        'project-pool',
        expect.objectContaining({
          settings: expect.objectContaining({ pool_quotas: { 'pool-east': { max_vusers: 250 } } }),
        }),
      )

      await selectSettingsSubnav(projectSection, 'Analysis')
      await flushPromises()
      expect(container.querySelector('#settings-projects-panel-analysis input[aria-label="Client render evidence"]')).toBeTruthy()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('tracks inline release creation as unsaved work and saves before switching applications', async () => {
    const appA = { id: 'app-a', project_id: 'project-1', name: 'Billing', created_at: '', updated_at: '' }
    const appB = { id: 'app-b', project_id: 'project-1', name: 'Orders', created_at: '', updated_at: '' }
    Object.assign(applicationContextMock, {
      applications: [appA, appB],
      activeApplication: appA,
      releases: [],
      activeRelease: null,
    })
    applicationApiMock.createRelease.mockResolvedValue({
      id: 'rel-new',
      application_id: 'app-a',
      name: '2026.06',
      created_at: '',
      updated_at: '',
    })

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <NavigationGuardProvider>
          <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="applications" onDestinationChange={vi.fn()} />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const appSection = container.querySelector('#settings-section-applications')!
    const releaseInput = appSection.querySelector<HTMLInputElement>('input[aria-label="Release name"]')!
    expect(releaseInput).toBeTruthy()
    await setFieldValue(releaseInput, '2026.06')

    const appBCard = Array.from(appSection.querySelectorAll<HTMLButtonElement>('.settings-app-card'))
      .find(button => button.textContent?.includes('Orders'))!
    await act(async () => appBCard.click())
    const modal = document.body.querySelector('.unsaved-changes-modal')
    expect(modal).toBeTruthy()

    const saveBtn = Array.from(modal!.querySelectorAll('button')).find(button => button.textContent === 'Save changes') as HTMLButtonElement | undefined
    await act(async () => saveBtn?.click())
    await flushPromises()

    expect(applicationApiMock.createRelease).toHaveBeenCalledWith('app-a', { name: '2026.06' })
    expect(applicationContextMock.setActiveApplication).toHaveBeenCalledWith(appB)
  })

  it('clears stale governance success notices and surfaces pool-quota failures across subsections', async () => {
    const pooled = {
      id: 'project-pool-fail',
      name: 'Pool Failover Project',
      settings: {
        max_vusers: 100,
        pool_quotas: { 'pool-east': { max_vusers: 100 } },
      },
      created_at: '2026-05-15T00:00:00Z',
      updated_at: '2026-05-15T00:00:00Z',
    }
    projectContextMock.activeProject = pooled
    seedProjectCatalog([pooled])
    fleetApiMock.listFleetPools.mockResolvedValue({ fleet_pools: [{ id: 'pool-east', name: 'East', status: 'active' }], count: 1 })
    projectApiMock.updateProject
      .mockResolvedValueOnce({
        ...pooled,
        settings: { ...pooled.settings, max_vusers: 300 },
        updated_at: '2026-05-16T00:00:00Z',
      })
      .mockRejectedValueOnce(new Error('Quota backend error'))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()

    const projectSection = container.querySelector('#settings-section-projects')!
    const maxVUsers = findSettingInput(projectSection, 'Project Max VUsers')!
    const quotaInput = projectSection.querySelector<HTMLInputElement>('.pp-row input[type="number"]')!
    await setFieldValue(maxVUsers, '300')
    await setFieldValue(quotaInput, '250')

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="github-policy" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()

    const saveAll = findButton('Save pending settings')!
    expect(saveAll.disabled).toBe(false)
    await act(async () => saveAll.click())
    await flushPromises()
    await flushPromises()

    expect(container.textContent).not.toContain('Saved project governance defaults for Pool Failover Project.')
    const alertsInProjects = Array.from(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).map(node => node.textContent)
    expect(alertsInProjects).toEqual(['Failed to save pool quotas for Pool Failover Project.'])

    // Switching outside Projects & compliance and triggering Save pending settings
    // surfaces quota and compliance failures visibly without duplicating alerts.
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    projectApiMock.updateProject.mockRejectedValueOnce(new Error('Quota backend error again'))
    await act(async () => findButton('Save pending settings')?.click())
    await flushPromises()
    await flushPromises()
    expect(Array.from(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).map(node => node.textContent)).toEqual([
      'Failed to save pool quotas for Pool Failover Project.',
    ])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await setFieldValue(findSettingInput(container.querySelector('#settings-section-projects')!, 'Project Max VUsers')!, '350')
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    projectApiMock.updateProject.mockRejectedValueOnce(new Error('Compliance write rejected'))
    await act(async () => findButton('Save pending settings')?.click())
    await flushPromises()
    await flushPromises()
    expect(Array.from(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).map(node => node.textContent)).toEqual([
      'Compliance write rejected',
    ])

    // Recovering back in Projects & compliance via local Save Project Governance or Cancel
    // must clear the global error notice so it does not stay stuck on other sections.
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await setFieldValue(findSettingInput(container.querySelector('#settings-section-projects')!, 'Project Max VUsers')!, '350')
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    projectApiMock.updateProject.mockRejectedValueOnce(new Error('Cross-section failure'))
    await act(async () => findButton('Save pending settings')?.click())
    await flushPromises()
    await flushPromises()
    expect(Array.from(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).map(node => node.textContent)).toEqual([
      'Cross-section failure',
    ])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    projectApiMock.updateProject.mockResolvedValue({
      ...pooled,
      settings: { max_vusers: 350, pool_quotas: { 'pool-east': { max_vusers: 250 } } },
      updated_at: '2026-05-16T00:00:00Z',
    })
    await act(async () => findButton('Save Project Governance')?.click())
    await flushPromises()
    await flushPromises()
    expect(container.textContent).toContain('Saved project governance defaults and pool quotas for Pool Failover Project.')
    expect(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).toHaveLength(0)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).toHaveLength(0)

    // Failing again from platform and then editing + cancelling in Projects must also clear the error.
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await setFieldValue(findSettingInput(container.querySelector('#settings-section-projects')!, 'Project Max VUsers')!, '400')
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    projectApiMock.updateProject.mockRejectedValueOnce(new Error('Failure before cancel'))
    await act(async () => findButton('Save pending settings')?.click())
    await flushPromises()
    await flushPromises()
    expect(Array.from(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).map(node => node.textContent)).toEqual([
      'Failure before cancel',
    ])
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await setFieldValue(findSettingInput(container.querySelector('#settings-section-projects')!, 'Project Max VUsers')!, '410')
    await act(async () => findButton('Cancel project changes')?.click())
    await flushPromises()
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).toHaveLength(0)

    // Pool-quota-only failure from platform must clear when saved via the card's own
    // "Save pool quotas" button or when the quota row is reverted to baseline.
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await setFieldValue(container.querySelector<HTMLInputElement>('#settings-section-projects .pp-row input[type="number"]')!, '320')
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    projectApiMock.updateProject.mockRejectedValueOnce(new Error('Pool-only failure'))
    await act(async () => findButton('Save pending settings')?.click())
    await flushPromises()
    await flushPromises()
    expect(Array.from(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).map(node => node.textContent)).toEqual([
      'Failed to save pool quotas for Pool Failover Project.',
    ])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    projectApiMock.updateProject.mockResolvedValueOnce({
      ...pooled,
      settings: { max_vusers: 350, pool_quotas: { 'pool-east': { max_vusers: 320 } } },
      updated_at: '2026-05-16T00:00:01Z',
    })
    await act(async () => findButton('Save pool quotas')?.click())
    await flushPromises()
    await flushPromises()
    expect(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).toHaveLength(0)
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).toHaveLength(0)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await setFieldValue(container.querySelector<HTMLInputElement>('#settings-section-projects .pp-row input[type="number"]')!, '340')
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    projectApiMock.updateProject.mockRejectedValueOnce(new Error('Pool-only failure 2'))
    await act(async () => findButton('Save pending settings')?.click())
    await flushPromises()
    await flushPromises()
    expect(Array.from(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).map(node => node.textContent)).toEqual([
      'Failed to save pool quotas for Pool Failover Project.',
    ])

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await setFieldValue(container.querySelector<HTMLInputElement>('#settings-section-projects .pp-row input[type="number"]')!, '320')
    expect(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).toHaveLength(0)
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(container.querySelectorAll('.settings-main > .settings-error-inline[role="alert"]')).toHaveLength(0)
  })

  it('does not overwrite activeRelease or newReleaseName if activeApplication switches while release creation is in flight', async () => {
    const appA = { id: 'app-a', project_id: 'project-1', name: 'Billing', created_at: '', updated_at: '' }
    const appB = { id: 'app-b', project_id: 'project-1', name: 'Orders', created_at: '', updated_at: '' }
    Object.assign(applicationContextMock, {
      applications: [appA, appB],
      activeApplication: appA,
      releases: [],
      activeRelease: null,
    })
    let resolveCreate!: (release: { id: string; application_id: string; name: string; created_at: string; updated_at: string }) => void
    applicationApiMock.createRelease.mockReturnValue(
      new Promise(resolve => {
        resolveCreate = resolve
      }),
    )

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="applications" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()

    const releaseInput = container.querySelector<HTMLInputElement>('#settings-section-applications input[aria-label="Release name"]')!
    await setFieldValue(releaseInput, '2026.06')
    const createBtn = findButton('Create release')!
    await act(async () => createBtn.click())

    // Switch active application to App B while App A release create is still in flight, then type a draft for App B.
    Object.assign(applicationContextMock, { activeApplication: appB })
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="applications" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    const appBReleaseInput = container.querySelector<HTMLInputElement>('#settings-section-applications input[aria-label="Release name"]')!
    await setFieldValue(appBReleaseInput, '2026.07')

    await act(async () => {
      resolveCreate({ id: 'rel-a', application_id: 'app-a', name: '2026.06', created_at: '', updated_at: '' })
    })
    await flushPromises()

    expect(applicationContextMock.setActiveRelease).not.toHaveBeenCalled()
    expect(container.querySelector<HTMLInputElement>('#settings-section-applications input[aria-label="Release name"]')?.value).toBe('2026.07')
  })

  it('defers inline field errors until blur, resets touched state on discard, and reveals destination issues on Review', async () => {
    const onDestinationChange = vi.fn()
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="prometheus" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()

    const promPanel = container.querySelector('#settings-integrations-panel-prometheus')!
    const urlInput = promPanel.querySelector<HTMLInputElement>('input[aria-label="Prometheus server URL"]')!
    await act(async () => {
      const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
      descriptor?.set?.call(urlInput, 'ftp://bad.example.test')
      urlInput.dispatchEvent(new Event('input', { bubbles: true }))
      urlInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(urlInput.getAttribute('aria-invalid')).toBeNull()
    expect(promPanel.querySelectorAll('.settings-field-error')).toHaveLength(0)
    expect(container.querySelector('.settings-errors')).toBeNull()

    await act(async () => {
      urlInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(urlInput.getAttribute('aria-invalid')).toBe('true')
    expect(document.getElementById(urlInput.getAttribute('aria-describedby') || '')?.textContent).toMatch(/Prometheus server URL/i)
    expect(promPanel.querySelectorAll('.settings-field-error').length).toBeGreaterThan(0)
    expect(container.querySelector('.settings-errors')?.textContent).toMatch(/Prometheus server URL/i)

    await act(async () => findButton('Discard Changes')?.click())
    await flushPromises()
    expect(urlInput.getAttribute('aria-invalid')).toBeNull()
    expect(promPanel.querySelectorAll('.settings-field-error')).toHaveLength(0)

    // Re-entering invalid input without blur remains suppressed until blur (discard cleared touchedFields).
    await act(async () => {
      const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
      descriptor?.set?.call(urlInput, 'ftp://still-untouched.example.test')
      urlInput.dispatchEvent(new Event('input', { bubbles: true }))
      urlInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(urlInput.getAttribute('aria-invalid')).toBeNull()
    await act(async () => findButton('Discard Changes')?.click())
    await flushPromises()

    // Enabling Grafana proxy with empty URL leaves grafana.base_url invalid; clicking Review from another section marks it touched.
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="grafana" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()
    const grafanaPanel = container.querySelector('#settings-integrations-panel-grafana')!
    const toggle = findSettingInput(grafanaPanel, 'Enable Grafana proxy') as HTMLInputElement
    await act(async () => { toggle.click() })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()
    const reviewBtn = Array.from(container.querySelectorAll('.settings-errors button')).find(b => b.textContent === 'Review') as HTMLButtonElement | undefined
    expect(reviewBtn).toBeTruthy()
    await act(async () => { reviewBtn?.click() })
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="grafana" onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()
    const grafanaAfterReview = container.querySelector('#settings-integrations-panel-grafana input[aria-label="Grafana server URL"]')!
    expect(grafanaAfterReview.getAttribute('aria-invalid')).toBe('true')
  })

  it('retains blank string numeric drafts in General and Integrations across unrelated capacity preset or reservation actions', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')!
    const maxConcurrent = findSettingInput(generalSection, 'Max Concurrent Tests')!
    await setFieldValue(maxConcurrent, '')
    expect(maxConcurrent.value).toBe('')
    expect(document.getElementById(maxConcurrent.getAttribute('aria-describedby') || '')?.textContent).toMatch(/Max concurrent tests/i)

    const clickNavDestination = async (title: string) => {
      const btn = Array.from(container.querySelectorAll<HTMLButtonElement>('#settings-task-navigation button')).find(
        item => item.firstChild?.textContent === title,
      )!
      expect(btn).toBeTruthy()
      await act(async () => btn.click())
    }

    await clickNavDestination('OpenSearch')
    const integrationsSection = container.querySelector('#settings-section-integrations')!
    const osTimeout = findSettingInput(integrationsSection, 'OpenSearch timeout (seconds)')!
    await setFieldValue(osTimeout, '')
    expect(osTimeout.value).toBe('')
    expect(document.getElementById(osTimeout.getAttribute('aria-describedby') || '')?.textContent).toMatch(/OpenSearch timeout/i)

    await clickNavDestination('Grafana')
    const grafanaTimeout = findSettingInput(integrationsSection, 'Grafana timeout (seconds)')!
    await setFieldValue(grafanaTimeout, '')
    expect(grafanaTimeout.value).toBe('')
    expect(document.getElementById(grafanaTimeout.getAttribute('aria-describedby') || '')?.textContent).toMatch(/Grafana timeout/i)

    // Scoped reservation add must not discard untouched drafts in other sections.
    await clickNavDestination('Standing allocations')
    await act(async () => findButton('Add standing allocation')?.click())

    await clickNavDestination('Controller & runtime')
    expect(findSettingInput(generalSection, 'Max Concurrent Tests')?.value).toBe('')
    await clickNavDestination('OpenSearch')
    expect(findSettingInput(integrationsSection, 'OpenSearch timeout (seconds)')?.value).toBe('')
    await clickNavDestination('Grafana')
    expect(findSettingInput(integrationsSection, 'Grafana timeout (seconds)')?.value).toBe('')
  })

  it('toggles mobile Settings navigation disclosure button and collapses on selection while hiding on Access routes', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="platform" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()

    const browseButton = container.querySelector<HTMLButtonElement>('.settings-browse-button')!
    const nav = container.querySelector<HTMLElement>('#settings-task-navigation')!
    expect(browseButton).toBeTruthy()
    expect(browseButton.hidden).toBe(false)
    expect(browseButton.getAttribute('aria-expanded')).toBe('false')
    expect(browseButton.getAttribute('aria-controls')).toBe('settings-task-navigation')
    expect(browseButton.getAttribute('aria-label')).toBe('Expand Settings navigation')
    expect(nav.classList.contains('is-open')).toBe(false)

    await act(async () => browseButton.click())
    expect(browseButton.getAttribute('aria-expanded')).toBe('true')
    expect(browseButton.getAttribute('aria-label')).toBe('Collapse Settings navigation')
    expect(nav.classList.contains('is-open')).toBe(true)

    const grafanaNavBtn = Array.from(nav.querySelectorAll('button')).find(btn => btn.textContent?.includes('Grafana'))!
    await act(async () => grafanaNavBtn.click())
    expect(browseButton.getAttribute('aria-expanded')).toBe('false')
    expect(nav.classList.contains('is-open')).toBe(false)

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="authentication" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(container.querySelector<HTMLButtonElement>('.settings-browse-button')?.hidden).toBe(true)
    expect(container.querySelector<HTMLElement>('#settings-task-navigation')?.hidden).toBe(true)
  })

  it('focuses destination title on clean mobile drawer selection and preserves open drawer across dirty Keep editing', async () => {
    function MobileDrawerHarness() {
      const [dest, setDest] = useState('platform')
      const [focusRequest, setFocusRequest] = useState<{ destination: string; control: string } | null>(null)
      const clearFocusRequest = () => setFocusRequest(null)
      const { runGuarded } = useNavigationGuardRunner()
      useEffect(() => {
        if (dest === 'authentication') {
          document.getElementById('mobile-drawer-harness-main')?.focus({ preventScroll: true })
        }
      }, [dest])
      return (
        <main id="mobile-drawer-harness-main" tabIndex={-1}>
          <SettingsPage
            theme="dark"
            onThemeChange={vi.fn()}
            destinationId={dest}
            focusRequest={focusRequest}
            onFocusHandled={clearFocusRequest}
            onDestinationChange={(next, control, options) => {
              commitGuardedNavigation(
                runGuarded,
                () => setDest(next),
                () => setFocusRequest(control ? { destination: next, control } : null),
                options?.preserveDraft ? ['system-settings'] : undefined,
              )
            }}
          />
        </main>
      )
    }
    const flushAnimationFrame = async () => {
      await act(async () => {
        await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
      })
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <MobileDrawerHarness />
          </TopbarContributionProvider>
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const browseButton = () => container.querySelector<HTMLButtonElement>('.settings-browse-button')!
    const nav = () => container.querySelector<HTMLElement>('#settings-task-navigation')!
    const navButton = (title: string) => Array.from(nav().querySelectorAll('button')).find(btn => btn.textContent?.includes(title))!

    // Clean drawer navigation collapses the drawer and lands focus on #settings-destination-title.
    await act(async () => browseButton().click())
    expect(nav().classList.contains('is-open')).toBe(true)
    await act(async () => {
      navButton('Grafana').focus()
      navButton('Grafana').click()
    })
    await flushAnimationFrame()
    expect(nav().classList.contains('is-open')).toBe(false)
    expect(document.activeElement?.id).toBe('settings-destination-title')
    expect(document.activeElement?.textContent).toBe('Grafana')

    // Dirty Grafana URL, then re-select active Grafana destination: closes drawer & focuses heading without prompt.
    const urlInput = container.querySelector<HTMLInputElement>('#settings-integrations-panel-grafana input[aria-label="Grafana server URL"]')!
    await setFieldValue(urlInput, 'https://draft-grafana.example.test')
    await act(async () => browseButton().click())
    expect(nav().classList.contains('is-open')).toBe(true)
    await act(async () => {
      navButton('Grafana').focus()
      navButton('Grafana').click()
    })
    await flushAnimationFrame()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(nav().classList.contains('is-open')).toBe(false)
    expect(document.activeElement?.id).toBe('settings-destination-title')

    // Selecting a different destination while dirty keeps the drawer open behind UnsavedChangesModal.
    await act(async () => browseButton().click())
    expect(nav().classList.contains('is-open')).toBe(true)
    const opensearchBtn = navButton('OpenSearch')
    await act(async () => {
      opensearchBtn.focus()
      opensearchBtn.click()
    })
    await flushPromises()
    expect(document.querySelector('[role="dialog"]')).toBeTruthy()
    expect(nav().classList.contains('is-open')).toBe(true)

    // Choosing "Keep editing" preserves the open drawer and restores focus to the trigger button.
    await act(async () => findButton('Keep editing')?.click())
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(nav().classList.contains('is-open')).toBe(true)
    expect(document.activeElement).toBe(navButton('OpenSearch'))

    // Choosing "Discard changes" closes the drawer and focuses the newly committed destination title.
    await act(async () => navButton('OpenSearch').click())
    await flushPromises()
    await act(async () => findButton('Discard changes')?.click())
    await flushAnimationFrame()
    expect(nav().classList.contains('is-open')).toBe(false)
    expect(document.activeElement?.id).toBe('settings-destination-title')
    expect(document.activeElement?.textContent).toBe('OpenSearch')

    // Transitioning from Settings -> Access overrides parent <main> synchronous route-focus on rAF.
    await act(async () => browseButton().click())
    expect(nav().classList.contains('is-open')).toBe(true)
    await act(async () => {
      navButton('Access & Security').focus()
      navButton('Access & Security').click()
    })
    await flushAnimationFrame()
    expect(document.activeElement?.id).toBe('settings-destination-title')
    expect(document.activeElement?.textContent).toBe('Authentication')
  })

  it('provides semantic htmlFor/describedby associations, explicit window and domain labels, and static checkbox captions', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')!
    expect(Array.from(generalSection.querySelectorAll('#settings-general-panel-platform .settings-checkbox-label span')).map(el => el.textContent)).toEqual(['Enabled', 'Enabled'])

    await selectSettingsSubnav(generalSection, 'Governance')
    await selectSettingsSubnav(generalSection, 'Schedule defaults')
    for (const label of ['Blackout window start time', 'Blackout window end time', 'Availability window start time', 'Availability window end time']) {
      const input = generalSection.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`)
      expect(input).toBeTruthy()
      const descId = input?.getAttribute('aria-describedby') || ''
      expect(descId).not.toBe('')
      expect(document.getElementById(descId)?.textContent?.trim()).not.toBe('')
    }

    await selectSettingsSubnav(generalSection, 'Script imports')
    expect(generalSection.querySelector('#settings-governance-panel-script-imports .settings-checkbox-label span')?.textContent).toBe('Allowed')

    await selectTopLevelSettingsTab('Performance thresholds')
    const thresholdsSection = container.querySelector('#settings-section-thresholds')!
    const sampleAgeLabel = Array.from(thresholdsSection.querySelectorAll<HTMLLabelElement>('label.setting-label'))
      .find(label => label.textContent === 'Max Telemetry Sample Age (ms)')
    expect(sampleAgeLabel).toBeTruthy()
    const sampleAgeInput = document.getElementById(sampleAgeLabel!.htmlFor) as HTMLInputElement | null
    expect(sampleAgeInput?.tagName).toBe('INPUT')
    const sampleAgeDesc = document.getElementById(sampleAgeInput?.getAttribute('aria-describedby') || '')
    expect(sampleAgeDesc?.textContent).toContain('End-to-end live telemetry budget')

    await selectTopLevelSettingsTab('Domains')
    const domainsSection = container.querySelector('#settings-section-domains')!
    expect(domainsSection.querySelector('input[aria-label="New domain name"]')).toBeTruthy()
    expect(domainsSection.querySelector('label[for="settings-domain-edit-name"]')?.textContent).toBe('Selected Domain')
  })

  it('deduplicates cleared invalid numeric drafts and tracks metrics interval, usage cadence, and Prometheus timeout defaults', async () => {
    const clickNavDestination = async (title: string) => {
      const btn = Array.from(container.querySelectorAll<HTMLButtonElement>('#settings-task-navigation button')).find(
        item => item.firstChild?.textContent === title,
      )!
      expect(btn).toBeTruthy()
      await act(async () => {
        btn.click()
      })
      await flushPromises()
    }

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()

    const generalSection = container.querySelector('#settings-section-general')!
    const maxConcurrent = findSettingInput(generalSection, 'Max Concurrent Tests')!
    const maxConcurrentRow = maxConcurrent.closest('.setting-row')!
    await setFieldValue(maxConcurrent, '0')
    expect(maxConcurrentRow.querySelectorAll('.settings-field-error')).toHaveLength(1)
    expect(maxConcurrentRow.querySelector('.settings-field-error')?.textContent).toMatch(/integer >= 1/i)

    await setFieldValue(maxConcurrent, '')
    expect(maxConcurrentRow.querySelectorAll('.settings-field-error')).toHaveLength(1)
    expect(maxConcurrentRow.querySelector('.settings-field-error')?.textContent).toBe('Max concurrent tests is required.')
    expect(container.querySelector('.settings-errors')?.textContent).toContain('Max concurrent tests is required.')
    expect(container.querySelector('.settings-errors')?.textContent).not.toMatch(/integer >= 1/i)

    await setFieldValue(maxConcurrent, '5')
    expect(maxConcurrentRow.querySelectorAll('.settings-field-error')).toHaveLength(0)
    expect(container.querySelector('.settings-errors')).toBeNull()

    const metricsInterval = findSettingInput(generalSection, 'Metrics Interval (seconds)')!
    const metricsIntervalRow = metricsInterval.closest('.setting-row')!
    await setFieldValue(metricsInterval, '')
    expect(metricsIntervalRow.querySelector('.settings-field-error')?.textContent).toBe('Metrics Interval (seconds) is required.')
    await setFieldValue(metricsInterval, '2')
    expect(metricsIntervalRow.querySelectorAll('.settings-field-error')).toHaveLength(0)

    const usageCadence = findSettingInput(generalSection, 'Usage Snapshot Cadence (seconds)')!
    const usageCadenceRow = usageCadence.closest('.setting-row')!
    await setFieldValue(usageCadence, '0')
    expect(usageCadenceRow.querySelectorAll('.settings-field-error')).toHaveLength(0)
    await setFieldValue(usageCadence, '')
    expect(usageCadenceRow.querySelector('.settings-field-error')?.textContent).toBe('Usage Snapshot Cadence (seconds) is required.')
    await setFieldValue(usageCadence, '0')
    expect(usageCadenceRow.querySelectorAll('.settings-field-error')).toHaveLength(0)

    await clickNavDestination('APEX platform graphs')
    const promPanel = container.querySelector('#settings-integrations-panel-prometheus')!
    const promTimeout = findSettingInput(promPanel, 'Timeout (seconds)')!
    await setFieldValue(promTimeout, '')
    expect(promPanel.querySelector('.settings-field-error')?.textContent).toBe('Prometheus timeout (seconds) is required.')
    await act(async () => findButton('Discard Changes')?.click())
    await flushPromises()
    expect(findSettingInput(container.querySelector('#settings-integrations-panel-prometheus')!, 'Timeout (seconds)')!.value).toBe('5')
  })

  // Post-blur field-error and row-state cleanup scenarios. These used to run as
  // one test that drove ~110 sequential full-page act() steps (~1.3 s alone)
  // and crossed vitest's 5 s default timeout under full-suite load, so each
  // scenario renders its own page now.
  describe('post-blur field errors and row-state cleanup', () => {
    // A timed-out test body is not stopped: vitest runs afterEach and the next
    // test while it keeps awaiting. The harness captures this test's container
    // and root (beforeEach reassigns the shared ones), looks buttons up only
    // inside that container, and checks the test's abort signal before every
    // interaction. Vitest aborts the signal in the timeout callback, before
    // afterEach, so a leaked body throws at its next step instead of acting on
    // the next test's page. The signal stays aborted on a retry of the same
    // test, so enabling retries here would fail every retry after a timeout.
    const renderPostBlurHarness = async (signal: AbortSignal) => {
      const host = container
      const testRoot = root
      const findHostButton = (label: string) => Array.from(host.querySelectorAll('button')).find(button => (
        button.textContent?.trim() === label || button.getAttribute('aria-label') === label
      ))
      const step = async (interaction: () => unknown) => {
        signal.throwIfAborted()
        await act(async () => {
          await interaction()
        })
      }
      const flush = async () => {
        signal.throwIfAborted()
        await flushPromises()
      }
      const clickElement = async (element: HTMLElement | null | undefined) => {
        signal.throwIfAborted()
        expect(element).toBeTruthy()
        await step(() => element?.click())
        await flush()
      }
      const clickButton = async (label: string) => {
        await clickElement(findHostButton(label))
      }
      const clickNavDestination = async (title: string) => {
        await clickElement(Array.from(host.querySelectorAll<HTMLButtonElement>('#settings-task-navigation button')).find(
          item => item.firstChild?.textContent === title,
        ))
      }
      const setValue = async (element: HTMLInputElement | HTMLSelectElement, value: string) => {
        signal.throwIfAborted()
        await setFieldValue(element, value)
      }
      const changeWithoutBlur = async (element: HTMLInputElement | HTMLSelectElement, value: string) => {
        await step(() => {
          const proto = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
          Object.getOwnPropertyDescriptor(proto, 'value')?.set?.call(element, value)
          element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
          element.dispatchEvent(new Event('change', { bubbles: true }))
        })
      }
      const blurField = async (element: HTMLElement) => {
        await step(() => element.dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
      }
      const selectSubnav = async (section: Element, label: string) => {
        signal.throwIfAborted()
        await selectGeneralSubnav(section, label)
      }

      await step(() => renderWithSettingsTopbar(testRoot, <SettingsPage theme="dark" onThemeChange={vi.fn()} />))
      await flush()
      return { host, step, flush, findHostButton, clickButton, clickElement, clickNavDestination, setValue, changeWithoutBlur, blurField, selectSubnav }
    }

    it('reveals webhook field errors after blur and keeps touched state aligned when rows are removed', async ({ signal }) => {
      const { host, flush, clickButton, clickElement, clickNavDestination, setValue, changeWithoutBlur, blurField } = await renderPostBlurHarness(signal)
      const webhookCardList = () => host.querySelectorAll('#settings-section-integrations .settings-notification-webhook-card')

      await clickNavDestination('Notification routes')
      await clickButton('Add Webhook')
      let webhookCards = webhookCardList()
      expect(webhookCards).toHaveLength(1)
      await setValue(webhookCards[0].querySelector('select') as HTMLSelectElement, 'dynatrace')
      await flush()

      webhookCards = webhookCardList()
      const urlInput = webhookCards[0].querySelector<HTMLInputElement>('input[placeholder="https://{environment}.live.dynatrace.com/api/v2/events/ingest"]')!
      const tokenInput = webhookCards[0].querySelector<HTMLInputElement>('input[placeholder="dt0c01..."]')!
      const timeoutInput = webhookCards[0].querySelector<HTMLInputElement>('input[placeholder="15"]')!
      await changeWithoutBlur(urlInput, '')
      expect(urlInput.getAttribute('aria-invalid')).toBeNull()
      expect(webhookCards[0].querySelectorAll('.settings-field-error')).toHaveLength(0)

      await blurField(urlInput)
      expect(urlInput.getAttribute('aria-invalid')).toBe('true')
      await blurField(tokenInput)
      expect(tokenInput.getAttribute('aria-invalid')).toBe('true')
      await changeWithoutBlur(timeoutInput, '500')
      expect(timeoutInput.getAttribute('aria-invalid')).toBeNull()
      await blurField(timeoutInput)
      expect(timeoutInput.getAttribute('aria-invalid')).toBe('true')
      expect(webhookCards[0].querySelectorAll('.settings-field-error').length).toBeGreaterThanOrEqual(3)

      await clickButton('Add Webhook')
      webhookCards = webhookCardList()
      expect(webhookCards).toHaveLength(2)
      // Removing row 1 preserves row 0's touched errors.
      await clickElement(Array.from(webhookCards[1].querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Remove'))
      webhookCards = webhookCardList()
      expect(webhookCards).toHaveLength(1)
      expect(webhookCards[0].querySelectorAll('.settings-field-error').length).toBeGreaterThanOrEqual(3)

      // Add row 1 with a touched URL error and remove row 0 -> surviving row 0 retains row 1's touched URL error.
      await clickButton('Add Webhook')
      webhookCards = webhookCardList()
      const secondUrlInput = webhookCards[1].querySelector<HTMLInputElement>('input[placeholder^="https://"]')!
      await blurField(secondUrlInput)
      expect(secondUrlInput.getAttribute('aria-invalid')).toBe('true')
      await clickElement(Array.from(webhookCards[0].querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Remove'))
      webhookCards = webhookCardList()
      expect(webhookCards).toHaveLength(1)
      expect(webhookCards[0].querySelector<HTMLInputElement>('input[placeholder^="https://"]')?.getAttribute('aria-invalid')).toBe('true')
      expect(webhookCards[0].querySelectorAll('.settings-field-error').length).toBeGreaterThanOrEqual(1)
    })

    it('reveals the schedule blackout window error only after blur', async ({ signal }) => {
      const { host, clickNavDestination, changeWithoutBlur, blurField } = await renderPostBlurHarness(signal)

      await clickNavDestination('Schedule defaults')
      const blackoutStart = host.querySelector<HTMLInputElement>('#settings-section-general input[aria-label="Blackout window start time"]')!
      await changeWithoutBlur(blackoutStart, '25:00')
      expect(blackoutStart.getAttribute('aria-invalid')).toBeNull()
      await blurField(blackoutStart)
      expect(blackoutStart.getAttribute('aria-invalid')).toBe('true')
      expect(host.querySelector('#settings-section-general .settings-field-error')?.textContent).toBeTruthy()
    })

    it('reveals the OIDC scopes error only after blur', async ({ signal }) => {
      const { host, setValue, changeWithoutBlur, blurField, selectSubnav } = await renderPostBlurHarness(signal)

      await selectSubnav(host.querySelector('#settings-section-general')!, 'Authentication')
      const authSection = host.querySelector('#settings-section-general')!
      await setValue(findSettingSelect(authSection, 'Access Control Mode')!, 'oidc')
      const scopesInput = findSettingInput(authSection, 'Scopes')!
      await changeWithoutBlur(scopesInput, '')
      expect(scopesInput.getAttribute('aria-invalid')).toBeNull()
      await blurField(scopesInput)
      expect(scopesInput.getAttribute('aria-invalid')).toBe('true')
      expect(scopesInput.closest('.setting-row')?.querySelector('.settings-field-error')?.textContent).toBeTruthy()
    })

    it('reveals the cross-field Grafana server URL error when the token field blurs', async ({ signal }) => {
      const { host, step, clickNavDestination, changeWithoutBlur, blurField } = await renderPostBlurHarness(signal)

      await clickNavDestination('Grafana')
      const grafanaPanel = host.querySelector('#settings-integrations-panel-grafana')!
      const grafanaToggle = findSettingInput(grafanaPanel, 'Enable Grafana proxy') as HTMLInputElement
      await step(() => grafanaToggle.click())
      const grafanaUrl = grafanaPanel.querySelector<HTMLInputElement>('input[aria-label="Grafana server URL"]')!
      const grafanaTokenEnv = grafanaPanel.querySelector<HTMLInputElement>('input[aria-label="Grafana service-account token environment variable"]')!
      await changeWithoutBlur(grafanaUrl, 'https://grafana.example.com')
      await changeWithoutBlur(grafanaTokenEnv, '')
      expect(grafanaUrl.getAttribute('aria-invalid')).toBeNull()
      await blurField(grafanaTokenEnv)
      expect(grafanaUrl.getAttribute('aria-invalid')).toBe('true')
      expect(grafanaUrl.closest('.setting-row')?.querySelector('.settings-field-error')?.textContent).toBeTruthy()
    })

    it('shows the Power BI credentials error immediately and the workspace ID error after blur', async ({ signal }) => {
      const { host, step, clickNavDestination, changeWithoutBlur, blurField } = await renderPostBlurHarness(signal)

      await clickNavDestination('Power BI')
      const powerbiPanel = host.querySelector('#settings-integrations-panel-powerbi')!
      const powerbiToggle = powerbiPanel.querySelector<HTMLInputElement>('.settings-checkbox-label input[type="checkbox"]')!
      await step(() => powerbiToggle.click())
      expect(powerbiPanel.querySelector('.settings-field-error')?.textContent).toBeTruthy()
      const workspaceInput = powerbiPanel.querySelector<HTMLInputElement>('input[aria-label="Power BI workspace ID"]')!
      await changeWithoutBlur(workspaceInput, 'bad-guid')
      expect(workspaceInput.getAttribute('aria-invalid')).toBeNull()
      await blurField(workspaceInput)
      expect(workspaceInput.getAttribute('aria-invalid')).toBe('true')
      expect(workspaceInput.closest('.setting-row')?.querySelector('.settings-field-error')?.textContent).toBeTruthy()
    })

    it('defers AI agent field errors until blur and flags temperature when the provider switches to Anthropic', async ({ signal }) => {
      const { host, step, clickButton, clickNavDestination, changeWithoutBlur, blurField } = await renderPostBlurHarness(signal)

      // Enabling the agent or typing suppresses field errors until the field blurs.
      await clickNavDestination('AI agent')
      const aiAgentPanel = host.querySelector('#settings-integrations-panel-ai-agent')!
      const aiEnableToggle = aiAgentPanel.querySelector<HTMLInputElement>('input[aria-label="Enable AI agent"]')!
      const aiModelInput = aiAgentPanel.querySelector<HTMLInputElement>('input[aria-label="AI agent model"]')!
      const aiBaseUrlInput = aiAgentPanel.querySelector<HTMLInputElement>('input[aria-label="AI agent base URL"]')!
      await step(() => aiEnableToggle.click())
      expect(aiModelInput.getAttribute('aria-invalid')).toBeNull()
      expect(aiAgentPanel.querySelector('.settings-field-error')).toBeNull()
      await changeWithoutBlur(aiBaseUrlInput, 'ftp://invalid.example.test')
      expect(aiBaseUrlInput.getAttribute('aria-invalid')).toBeNull()
      await blurField(aiBaseUrlInput)
      expect(aiBaseUrlInput.getAttribute('aria-invalid')).toBe('true')
      expect(aiBaseUrlInput.closest('.setting-row')?.querySelector('.settings-field-error')?.textContent).toContain('http or https')
      await blurField(aiModelInput)
      expect(aiModelInput.getAttribute('aria-invalid')).toBe('true')
      expect(aiModelInput.closest('.setting-row')?.querySelector('.settings-field-error')?.textContent).toContain('Model name is required')
      await clickButton('Discard Changes')

      // Switching the provider to anthropic while temperature > 1 immediately surfaces the cross-field temperature error.
      const aiProviderSelect = aiAgentPanel.querySelector<HTMLSelectElement>('select[aria-label="AI agent provider"]')!
      const aiTempInput = aiAgentPanel.querySelector<HTMLInputElement>('input[aria-label="AI agent temperature"]')!
      await changeWithoutBlur(aiTempInput, '1.5')
      expect(aiTempInput.getAttribute('aria-invalid')).toBeNull()
      const nativeSelectSetter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set
      await step(() => {
        nativeSelectSetter?.call(aiProviderSelect, 'anthropic')
        aiProviderSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(aiTempInput.getAttribute('aria-invalid')).toBe('true')
      expect(aiTempInput.closest('.setting-row')?.querySelector('.settings-field-error')?.textContent).toContain('between 0 and 1')
    })

    it('keeps standing allocation drafts and touched state aligned when rows are added and removed', async ({ signal }) => {
      const { host, clickButton, clickElement, clickNavDestination, setValue } = await renderPostBlurHarness(signal)
      const reservedInputList = () => host.querySelectorAll<HTMLInputElement>('#settings-section-capacity input[aria-label="Reserved generators"]')
      const removeButtonFor = (input: HTMLInputElement) => Array.from(input.closest('div')?.parentElement?.querySelectorAll('button') ?? [])
        .find(btn => btn.textContent?.trim() === 'Remove')

      await clickNavDestination('Standing allocations')
      await clickButton('Add standing allocation')
      let reservedInputs = reservedInputList()
      expect(reservedInputs).toHaveLength(1)
      await setValue(reservedInputs[0], '')
      expect(reservedInputs[0].value).toBe('')
      await clickButton('Add standing allocation')
      reservedInputs = reservedInputList()
      expect(reservedInputs).toHaveLength(2)
      expect(reservedInputs[0].value).toBe('')
      // Removing row 1 preserves row 0's blank draft and touched error.
      await clickElement(removeButtonFor(reservedInputs[1]))
      reservedInputs = reservedInputList()
      expect(reservedInputs).toHaveLength(1)
      expect(reservedInputs[0].value).toBe('')
      expect(reservedInputs[0].getAttribute('aria-invalid')).toBe('true')

      // Removing valid row 0 shifts row 1's blank draft + touched state down to row 0.
      await clickButton('Add standing allocation')
      reservedInputs = reservedInputList()
      await setValue(reservedInputs[0], '2')
      await setValue(reservedInputs[1], '')
      await clickElement(removeButtonFor(reservedInputs[0]))
      reservedInputs = reservedInputList()
      expect(reservedInputs).toHaveLength(1)
      expect(reservedInputs[0].value).toBe('')
      expect(reservedInputs[0].getAttribute('aria-invalid')).toBe('true')
    })

    it('keeps phase latency rule state aligned on removal and reveals duplicate rules on Percentile or Rule 1 blur', async ({ signal }) => {
      const { host, step, findHostButton, clickButton, clickElement, clickNavDestination, setValue, changeWithoutBlur, blurField } = await renderPostBlurHarness(signal)
      const addTwoPhaseRules = async () => {
        await step(() => {
          const addRule = findHostButton('Add phase rule')
          expect(addRule).toBeTruthy()
          addRule?.click()
        })
        await clickButton('Add phase rule')
      }

      await clickNavDestination('Alert & stop policies')
      await addTwoPhaseRules()
      const thresholdsSection = host.querySelector('#settings-section-thresholds')!
      const phaseMaxInputs = () => Array.from(thresholdsSection.querySelectorAll<HTMLInputElement>('input[aria-label$=" max (ms)"]'))
      expect(phaseMaxInputs()).toHaveLength(2)
      await setValue(phaseMaxInputs()[0], '-5')
      expect(phaseMaxInputs()[0].getAttribute('aria-invalid')).toBe('true')
      // Removing row 1 preserves row 0's touched max_ms error.
      await clickElement(thresholdsSection.querySelector<HTMLButtonElement>('button[aria-label="Remove phase rule 2"]'))
      expect(phaseMaxInputs()).toHaveLength(1)
      expect(phaseMaxInputs()[0].getAttribute('aria-invalid')).toBe('true')
      // Removing invalid row 0 clears index 0 touched state so surviving valid row 1 -> row 0 starts clean.
      await clickButton('Add phase rule')
      await clickElement(thresholdsSection.querySelector<HTMLButtonElement>('button[aria-label="Remove phase rule 1"]'))
      expect(phaseMaxInputs()).toHaveLength(1)
      await changeWithoutBlur(phaseMaxInputs()[0], '-2')
      expect(phaseMaxInputs()[0].getAttribute('aria-invalid')).toBeNull()

      // Duplicate collision revealed when blurring Rule 2's Percentile select
      await clickButton('Discard Changes')
      await addTwoPhaseRules()
      const rule2Phase = thresholdsSection.querySelector<HTMLSelectElement>('select[aria-label="Phase rule 2 phase"]')!
      const rule2Percentile = thresholdsSection.querySelector<HTMLSelectElement>('select[aria-label="Phase rule 2 percentile"]')!
      await changeWithoutBlur(rule2Percentile, '99')
      await changeWithoutBlur(rule2Phase, 'dns')
      expect(rule2Phase.getAttribute('aria-invalid')).toBeNull()
      await changeWithoutBlur(rule2Percentile, '95')
      expect(rule2Phase.getAttribute('aria-invalid')).toBeNull()
      await blurField(rule2Percentile)
      expect(rule2Phase.getAttribute('aria-invalid')).toBe('true')
      expect(thresholdsSection.textContent).toContain('Phase rule 2: another rule already judges this phase and percentile.')

      // Duplicate collision revealed when editing Rule 1's Phase select to match Rule 2
      await clickButton('Discard Changes')
      await addTwoPhaseRules()
      const rule1Phase = thresholdsSection.querySelector<HTMLSelectElement>('select[aria-label="Phase rule 1 phase"]')!
      const nextRule2Phase = thresholdsSection.querySelector<HTMLSelectElement>('select[aria-label="Phase rule 2 phase"]')!
      await changeWithoutBlur(rule1Phase, 'connect')
      expect(nextRule2Phase.getAttribute('aria-invalid')).toBeNull()
      await blurField(rule1Phase)
      expect(nextRule2Phase.getAttribute('aria-invalid')).toBe('true')
      expect(thresholdsSection.textContent).toContain('Phase rule 2: another rule already judges this phase and percentile.')
    })
  })

  it('preserves stored navigation section across Personal preferences and redirects Project Admins off stored domains', async () => {
    window.localStorage.setItem('apexload.settings.section', JSON.stringify('capacity'))
    window.localStorage.setItem('apexload.settings.generalSubsection', JSON.stringify('usage'))

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="preferences" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="projects" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    expect(JSON.parse(window.localStorage.getItem('apexload.settings.generalSubsection') || '""')).toBe('usage')

    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: 'Governance.',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system', allowed: false },
            { id: 'manage_domains', label: 'Manage domains', allowed: false },
            { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'project' },
          ],
        },
      ],
    })
    window.localStorage.setItem('apexload.settings.section', JSON.stringify('domains'))
    const onDestinationChange = vi.fn()
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} onDestinationChange={onDestinationChange} />)
    })
    await flushPromises()
    await flushPromises()
    expect(onDestinationChange).toHaveBeenCalledWith('projects', undefined, { preserveDraft: true, replace: true })
  })

  it('shows contextual help for the active panel and focused field, resets on destination switch, and jumps from configured settings', async () => {
    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()

    const layout = container.querySelector('.settings-tabbed-layout')!
    expect(layout.classList.contains('has-settings-right-rail')).toBe(true)

    const rail = container.querySelector('[data-testid="settings-right-rail"]')!
    expect(rail).toBeTruthy()
    expect(rail.querySelector('[data-testid="settings-panel-help"]')?.textContent).toContain('Controller & runtime')

    const maxConcurrent = findSettingInput(container, 'Max Concurrent Tests')!
    expect(maxConcurrent).toBeTruthy()
    await act(async () => {
      maxConcurrent.focus()
      maxConcurrent.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('Max Concurrent Tests')
    expect(rail.querySelector('[data-testid="settings-help-default-value"]')?.textContent).toBe('10')

    await setFieldValue(maxConcurrent, '28')
    expect(rail.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('28')
    expect(rail.querySelector('[data-testid="settings-help-saved-value"]')?.textContent).toBe('10')
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('Unsaved')

    const panelOverviewBtn = Array.from(rail.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Panel overview')!
    await act(async () => { panelOverviewBtn.click() })
    expect(rail.querySelector('[data-testid="settings-panel-help"]')?.textContent).toContain('Controller & runtime')

    await act(async () => {
      maxConcurrent.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.querySelector('[data-testid="settings-field-help"]')).toBeTruthy()

    await selectTopLevelSettingsTab('Domains')
    expect(rail.querySelector('[data-testid="settings-panel-help"]')?.textContent).toContain('Domains & placement defaults')
    expect(rail.querySelector('[data-testid="settings-field-help"]')).toBeNull()

    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })
    const concurrentEntry = rail.querySelector('[data-setting-entry="general.max_concurrent_tests"]')!
    expect(concurrentEntry.textContent).toContain('28')
    expect(concurrentEntry.textContent).toContain('Unsaved')

    const errorRateJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="thresholds.max_error_rate_pct"] button.settings-configured-jump')!
    await act(async () => {
      errorRateJump.click()
    })
    await act(async () => {
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(container.querySelector('#settings-destination-title')?.textContent).toBe('Alert & stop policies')
    expect(document.activeElement).toBe(findSettingInput(container, 'Max Error Rate (%)'))

    const collapseBtn = rail.querySelector<HTMLButtonElement>('button[aria-label="Collapse right sidebar"]')!
    await act(async () => { collapseBtn.click() })
    expect(layout.classList.contains('right-rail-collapsed')).toBe(true)
    expect(window.localStorage.getItem('apexload.settings.rightRailCollapsed')).toBe('true')
    const expandBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Expand right sidebar"]')!
    await act(async () => { expandBtn.click() })
    expect(layout.classList.contains('right-rail-collapsed')).toBe(false)
    expect(container.querySelector('[data-testid="settings-right-rail"]')).toBeTruthy()
  })

  it('resolves powerbi client secret env var, opens closed GitHub details on jump, targets Add Rule cleanly, and drops cancelled dirty-guard jumps', async () => {
    function DirtyGuardStub({ dirty }: { dirty: boolean }) {
      const register = useContext(NavigationGuardRegisterContext)
      useEffect(() => register({
        id: 'external-panel-guard',
        label: 'External Panel',
        canSave: false,
        isDirty: () => dirty,
        save: async () => true,
        discard: () => {},
      }, dirty), [register, dirty])
      return null
    }

    function Harness({ externalDirty }: { externalDirty: boolean }) {
      return (
        <NavigationGuardProvider>
          <TopbarContributionProvider>
            <SettingsTopbarHarness />
            <DirtyGuardStub dirty={externalDirty} />
            <SettingsPage theme="dark" onThemeChange={vi.fn()} />
          </TopbarContributionProvider>
        </NavigationGuardProvider>
      )
    }

    await act(async () => {
      root.render(<Harness externalDirty={false} />)
    })
    await flushPromises()
    await flushPromises()

    const rail = container.querySelector('[data-testid="settings-right-rail"]')!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })

    // 1) Jumping to github.app_id automatically opens its closed <details> container and focuses the input.
    const appIdJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="github.app_id"] button.settings-configured-jump')!
    await act(async () => { appIdJump.click() })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    const appIdInput = container.querySelector<HTMLInputElement>('[data-setting-field="github.app_id"] input')!
    expect(appIdInput.closest('details')?.open).toBe(true)
    expect(document.activeElement).toBe(appIdInput)

    // 2) Clicking/focusing powerbi.client_secret_env_var resolves Help AND Configured jump focuses that input.
    const powerBiJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="powerbi.client_secret_env_var"] button.settings-configured-jump')!
    await act(async () => { powerBiJump.click() })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    const powerBiSecretInput = container.querySelector<HTMLInputElement>('[data-setting-field="powerbi.client_secret_env_var"] input')!
    expect(document.activeElement).toBe(powerBiSecretInput)
    expect(rail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('powerbi.client_secret_env_var')

    // 3) Jumping to project.redaction_rules with >=1 rule focuses the rule input, and with 0 rules focuses Add Rule.
    const redactionJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="project.redaction_rules"] button.settings-configured-jump')!
    await act(async () => { redactionJump.click() })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    const firstRuleInput = container.querySelector<HTMLInputElement>('.project-redaction-rule-list input')!
    expect(document.activeElement).toBe(firstRuleInput)

    const removeRuleButton = container.querySelector<HTMLButtonElement>('.project-redaction-rule-card button')!
    await act(async () => { removeRuleButton.click() })
    await act(async () => { redactionJump.click() })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    const addRuleButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Add Rule')!
    expect(document.activeElement).toBe(addRuleButton)

    // 4) Cancelled dirty-guard jump ("Keep editing") must not replay on a subsequent normal navigation.
    await act(async () => {
      root.render(<Harness externalDirty={true} />)
    })
    await flushPromises()
    const errorRateJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="thresholds.max_error_rate_pct"] button.settings-configured-jump')!
    await act(async () => { errorRateJump.click() })
    const keepEditingBtn = Array.from(document.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Keep editing')!
    expect(keepEditingBtn).toBeTruthy()
    await act(async () => { keepEditingBtn.click() })
    expect(container.querySelector('#settings-destination-title')?.textContent).toBe('Project redaction rules')

    await act(async () => {
      root.render(<Harness externalDirty={false} />)
    })
    await flushPromises()
    await selectTopLevelSettingsTab('Performance thresholds')
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(container.querySelector('#settings-destination-title')?.textContent).toBe('Alert & stop policies')
    expect(document.activeElement).not.toBe(findSettingInput(container, 'Max Error Rate (%)'))
  })

  it('moves focus to the section heading when Configured jump targets a disabled control', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: 'Controller-wide settings.',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Update settings', allowed: false },
          ],
        },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()

    const rail = container.querySelector('[data-testid="settings-right-rail"]')!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })

    const maxConcurrentJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="general.max_concurrent_tests"] button.settings-configured-jump')!
    expect(maxConcurrentJump).toBeTruthy()
    maxConcurrentJump.focus()
    await act(async () => { maxConcurrentJump.click() })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })

    const headingEl = container.querySelector<HTMLElement>('#settings-destination-title')
    expect(document.activeElement).toBe(headingEl)
    expect(document.activeElement).not.toBe(maxConcurrentJump)
  })

  it('reconciles selectedFieldTarget when removing the selected or an earlier indexed webhook or reservation row', async () => {
    const base = await apiMock.getSystemSettings()
    apiMock.getSystemSettings.mockResolvedValue({
      ...base,
      notifications: {
        webhooks: [
          { name: 'Hook One', format: 'slack', url: 'https://hooks.slack.com/services/ONE', has_api_token: false, enabled: true },
          { name: 'Hook Two', format: 'slack', url: 'https://hooks.slack.com/services/TWO', has_api_token: false, enabled: true },
        ],
      },
      capacity_planning: {
        ...base.capacity_planning,
        reservations: [
          { project_id: 'project-1', reserved_generators: 2 },
          { project_id: 'project-1', reserved_generators: 5 },
        ],
      },
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()

    const clickNavDestination = async (title: string) => {
      const btn = Array.from(container.querySelectorAll<HTMLButtonElement>('#settings-task-navigation button')).find(
        item => item.firstChild?.textContent === title,
      )!
      expect(btn).toBeTruthy()
      await act(async () => { btn.click() })
    }

    const rail = container.querySelector('[data-testid="settings-right-rail"]')!
    await clickNavDestination('Notification routes')
    const hookTwoUrl = container.querySelector<HTMLInputElement>('[data-setting-field="notifications.webhooks.url"][data-setting-row-index="1"] input')!
    await act(async () => {
      hookTwoUrl.focus()
      hookTwoUrl.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('https://hooks.slack.com/services/TWO')

    // Removing the selected row clears the orphaned inspector back to the destination overview.
    const hookCards = Array.from(container.querySelectorAll('.settings-notification-webhook-card'))
    const removeSecondHook = Array.from(hookCards[1].querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Remove')!
    await act(async () => { removeSecondHook.click() })
    expect(rail.querySelector('[data-testid="settings-field-help"]')).toBeNull()
    expect(rail.querySelector('[data-testid="settings-panel-help"]')).toBeTruthy()

    // Removing an earlier row shifts a selected higher rowIndex down instead of leaving it out of bounds.
    await clickNavDestination('Standing allocations')
    const resCards = Array.from(container.querySelectorAll('.capacity-reservation-row'))
    const resTwoGen = resCards[1].querySelector<HTMLInputElement>('input[data-setting-field="capacity_planning.reservations.reserved_generators"]')!
    await act(async () => {
      resTwoGen.focus()
      resTwoGen.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('5')

    const removeFirstRes = Array.from(resCards[0].querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Remove')!
    await act(async () => { removeFirstRes.click() })
    expect(rail.querySelector('[data-testid="settings-field-help"]')).toBeTruthy()
    expect(rail.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('5')
    expect(rail.querySelector('[data-testid="settings-help-saved-value"]')?.textContent).toBe('2')

    // Partial removal Configured entries jump to Add buttons, highlight only the collection entry, and render collection Help.
    const helpTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Help'))!
    const configuredTab = Array.from(rail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    // Even though the surviving card's diagnostics buttons precede Add Webhook in DOM order, Jump targets Add Webhook.
    await act(async () => { configuredTab.click() })

    const removedWebhookJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="notifications.webhooks"] button.settings-configured-jump')!
    expect(removedWebhookJump).toBeTruthy()
    await act(async () => { removedWebhookJump.click() })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    const previewPayloadBtn = findButton('Preview sample payload')!
    const addHookBtnAfterJump = findButton('Add Webhook')!
    expect(Boolean(previewPayloadBtn.compareDocumentPosition(addHookBtnAfterJump) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true)
    expect(document.activeElement).toBe(addHookBtnAfterJump)
    expect(rail.querySelector('[data-setting-entry="notifications.webhooks"].selected')).toBeTruthy()
    expect(rail.querySelector('[data-setting-entry="notifications.webhooks.url"].selected')).toBeNull()

    await act(async () => { helpTab.click() })
    expect(rail.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('1 route')
    expect(rail.querySelector('[data-testid="settings-help-saved-value"]')?.textContent).toBe('2 routes')

    await act(async () => { configuredTab.click() })
    const removedResJump = rail.querySelector<HTMLButtonElement>('[data-setting-entry="capacity_planning.reservations"] button.settings-configured-jump')!
    expect(removedResJump).toBeTruthy()
    await act(async () => { removedResJump.click() })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(document.activeElement?.textContent?.trim()).toBe('Add standing allocation')
    expect(rail.querySelector('[data-setting-entry="capacity_planning.reservations"].selected')).toBeTruthy()

    await act(async () => { helpTab.click() })
    expect(rail.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('1 allocation')
    expect(rail.querySelector('[data-testid="settings-help-saved-value"]')?.textContent).toBe('2 allocations')

    // Phase latency Configured jump focuses Add phase rule when empty and the first rule <select> when populated.
    await act(async () => { configuredTab.click() })
    await act(async () => {
      rail.querySelector<HTMLButtonElement>('[data-setting-entry="thresholds.phase_latency"] button.settings-configured-jump')!.click()
    })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    const addPhaseRuleBtn = findButton('Add phase rule')!
    expect(document.activeElement).toBe(addPhaseRuleBtn)
    await act(async () => { addPhaseRuleBtn.click() })
    await act(async () => {
      rail.querySelector<HTMLButtonElement>('[data-setting-entry="thresholds.phase_latency"] button.settings-configured-jump')!.click()
    })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(document.activeElement).toBe(container.querySelector('select[aria-label="Phase rule 1 phase"]'))

    // Discarding pending edits clamps an out-of-bounds selected row index back to the Panel overview.
    await clickNavDestination('Notification routes')
    const addWebhookBtn = findButton('Add Webhook')!
    await act(async () => { addWebhookBtn.click() })
    await act(async () => { findButton('Add Webhook')!.click() })
    const addedHookUrl = container.querySelector<HTMLInputElement>('[data-setting-field="notifications.webhooks.url"][data-setting-row-index="2"] input')!
    await act(async () => {
      addedHookUrl.focus()
      addedHookUrl.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(rail.querySelector('[data-testid="settings-field-help"]')).toBeTruthy()

    await act(async () => { findButton('Discard Changes')!.click() })
    expect(rail.querySelector('[data-testid="settings-field-help"]')).toBeNull()
    expect(rail.querySelector('[data-testid="settings-panel-help"]')).toBeTruthy()
  })

  it('mounts AccessRightRail on accessSettings views, handles field-jump after load, and dispatches onOpenAccessView', async () => {
    window.localStorage.setItem('apexload.access.rightRailTab', 'details')
    const onOpenAccessView = vi.fn()
    const onFocusHandled = vi.fn()

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          destinationId="authentication"
          theme="dark"
          onThemeChange={vi.fn()}
          onOpenAccessView={onOpenAccessView}
          accessCounts={{ users: 9, accounts: 3 }}
          focusRequest={{ destination: 'authentication', control: 'field-jump:auth.mode' }}
          onFocusHandled={onFocusHandled}
        />,
      )
    })
    await flushPromises()
    await flushPromises()
    await act(async () => {
      await new Promise(resolve => requestAnimationFrame(resolve))
    })

    const accessRail = container.querySelector('[data-testid="access-right-rail"]')!
    expect(accessRail).toBeTruthy()
    expect(container.querySelector('[data-testid="settings-right-rail"]')).toBeNull()

    const tabs = Array.from(accessRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs.map(t => t.textContent?.replace(/\d+$/, '').trim())).toEqual(['Help', 'Configured'])
    expect(tabs[0].getAttribute('aria-selected')).toBe('true')
    expect(onFocusHandled).toHaveBeenCalled()
    expect(document.activeElement).toBe(findSettingSelect(container, 'Access Control Mode'))
    expect(accessRail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('auth.mode')

    const collapseBtn = accessRail.querySelector<HTMLButtonElement>('button[aria-label="Collapse right sidebar"]')!
    await act(async () => { collapseBtn.click() })
    expect(window.localStorage.getItem('apexload.access.rightRailCollapsed')).toBe('true')
    expect(window.localStorage.getItem('apexload.settings.rightRailCollapsed')).toBeNull()

    const expandBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Expand right sidebar"]')!
    await act(async () => { expandBtn.click() })

    const configuredTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="access-right-rail"] [role="tab"]'))
      .find(t => t.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })
    const usersJump = container.querySelector<HTMLButtonElement>('[data-testid="access-right-rail"] [data-setting-entry="access.identity.users"] button.settings-configured-jump')!
    await act(async () => { usersJump.click() })
    expect(onOpenAccessView).toHaveBeenCalledWith('users')
  })

  it('omits 403 deployment load errors in AccessRightRail for project admins and keeps Access review queue with manage_users', async () => {
    apiMock.getSystemSettings.mockRejectedValue(new Error('Forbidden'))
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [
            { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'project' },
            { id: 'manage_users', label: 'Manage users', allowed: true, grant_source: 'global' },
          ],
        },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          destinationId="redaction"
          theme="dark"
          onThemeChange={vi.fn()}
          authStatus={{
            enabled: true,
            authenticated: true,
            mode: 'oidc',
            user: { subject: 'padmin', display_name: 'Project Admin', global_roles: [] },
          }}
        />,
      )
    })
    await flushPromises()
    await flushPromises()

    const accessRail = container.querySelector('[data-testid="access-right-rail"]')!
    const configuredTab = Array.from(accessRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(t => t.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })

    expect(accessRail.textContent).not.toContain('Deployment settings could not be loaded')
    expect(accessRail.querySelector('[data-setting-entry="auth.mode"]')?.textContent).toContain('Native OIDC')
    expect(accessRail.querySelector('[data-setting-entry="access.identity.review"]')).toBeTruthy()

    // Clicking a disabled deployment field <label> on Authentication must also show runtime authStatus.mode in Help rather than DEFAULT_SETTINGS ('Dev Bypass').
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          destinationId="authentication"
          theme="dark"
          onThemeChange={vi.fn()}
          authStatus={{
            enabled: true,
            authenticated: true,
            mode: 'oidc',
            user: { subject: 'padmin', display_name: 'Project Admin', global_roles: [] },
          }}
        />,
      )
    })
    await flushPromises()
    await flushPromises()

    const helpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="access-right-rail"] [role="tab"]'))
      .find(t => t.textContent?.trim() === 'Help')!
    await act(async () => { helpTab.click() })
    const authModeLabel = Array.from(container.querySelectorAll<HTMLLabelElement>('label'))
      .find(el => el.textContent?.includes('Access Control Mode'))!
    expect(authModeLabel).toBeTruthy()
    expect(container.textContent).toContain('Restricted view: Global settings read permission is required')
    expect(container.textContent).toContain('Active: Native OIDC')
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Access Control Mode"]')?.value).toBe('oidc')
    expect(container.textContent).not.toContain('Saved: Dev Bypass')
    expect(container.textContent).not.toContain('Development Bypass')
    expect(container.textContent).not.toContain('Open access for local development')
    expect(container.querySelector('[data-testid="auth-mode-restart-pending"]')).toBeNull()
    await act(async () => {
      authModeLabel.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const fieldHelp = container.querySelector('[data-testid="settings-field-help"]')!
    expect(fieldHelp.textContent).toContain('auth.mode')
    expect(fieldHelp.querySelector('[data-testid="settings-help-current-value"]')?.textContent).toBe('Native OIDC')
    expect(fieldHelp.textContent).not.toContain('Current value: Dev Bypass')

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          destinationId="imports"
          theme="dark"
          onThemeChange={vi.fn()}
          authStatus={{
            enabled: true,
            authenticated: true,
            mode: 'oidc',
            user: { subject: 'padmin', display_name: 'Project Admin', global_roles: [] },
          }}
        />,
      )
    })
    await flushPromises()
    await flushPromises()
    const importsPanel = container.querySelector('#settings-governance-panel-script-imports')!
    expect(importsPanel.textContent).toContain('Restricted')
    expect(importsPanel.textContent).toContain('Global Settings Permission Required')
    expect(importsPanel.querySelector('input[aria-label="Allow source secret migration"]')).toBeNull()

    // On Roles & access matrix without view_system, runtime authStatus.mode overrides fallback DEFAULT_SETTINGS ('dev'),
    // and non-audit views omit stale '0 recent events' in AccessRightRail Configured.
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          destinationId="roles"
          theme="dark"
          onThemeChange={vi.fn()}
          authStatus={{
            enabled: true,
            authenticated: true,
            mode: 'oidc',
            user: { subject: 'padmin', display_name: 'Project Admin', global_roles: [] },
          }}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('.roles-matrix-panel')).toBeTruthy()
    expect(container.textContent).not.toContain('Development bypass is active')
    const rolesRail = container.querySelector('[data-testid="access-right-rail"]')!
    const rolesConfiguredTab = Array.from(rolesRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(t => t.textContent?.includes('Configured'))!
    await act(async () => { rolesConfiguredTab.click() })
    expect(rolesRail.querySelector('[data-setting-entry="access.governance.audit"]')?.textContent).toContain(
      'Recent security & policy audit trail',
    )
    expect(rolesRail.querySelector('[data-setting-entry="access.governance.audit"]')?.textContent).not.toContain('0 recent events')
  })

  it('defers field-jump focus until delayed getAuthEffectiveAccess and FeatureAccessPanel loading finish, and focuses Audit action on Configured jump', async () => {
    let resolveAccess!: (value: unknown) => void
    const delayedAccess = new Promise(resolve => { resolveAccess = resolve })
    apiMock.getAuthEffectiveAccess.mockReturnValue(delayedAccess)

    const onFocusHandledFeatures = vi.fn()
    function ControlledFeaturesAndAuditHarness() {
      const [dest, setDest] = useState('features')
      const [req, setReq] = useState<{ destination: string; control: string } | null>({
        destination: 'features',
        control: 'field-jump:features.toggle',
      })
      return (
        <SettingsPage
          destinationId={dest}
          theme="dark"
          onThemeChange={vi.fn()}
          focusRequest={req}
          onDestinationChange={(nextDest, control) => {
            setDest(nextDest)
            setReq(control ? { destination: nextDest, control } : null)
          }}
          onFocusHandled={() => {
            onFocusHandledFeatures()
            setReq(null)
          }}
        />
      )
    }

    await act(async () => {
      renderWithSettingsTopbar(root, <ControlledFeaturesAndAuditHarness />)
    })
    await flushPromises()
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(onFocusHandledFeatures).not.toHaveBeenCalled()

    await act(async () => {
      resolveAccess({
        enabled: true,
        authenticated: true,
        project_id: 'project-1',
        resources: [
          {
            id: 'system_configuration',
            name: 'System Configuration',
            description: '',
            operations: [
              { id: 'manage_system', label: 'Manage system', allowed: true, grant_source: 'global' },
              { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'global' },
              { id: 'view_audit', label: 'View audit', allowed: true, grant_source: 'global' },
            ],
          },
        ],
      })
    })
    await flushPromises()
    await flushPromises()
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })

    expect(onFocusHandledFeatures).toHaveBeenCalledTimes(1)
    expect(document.activeElement).toBe(container.querySelector('#settings-section-feature-access [data-setting-field="features.domain"] select'))

    // Jumping to Governance audit in Configured focuses the Audit action input and opens its field help.
    const accessRail = container.querySelector('[data-testid="access-right-rail"]')!
    const configuredTab = Array.from(accessRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(t => t.textContent?.includes('Configured'))!
    await act(async () => { configuredTab.click() })
    const auditJump = accessRail.querySelector<HTMLButtonElement>('[data-setting-entry="access.governance.audit"] button.settings-configured-jump')!
    await act(async () => { auditJump.click() })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(document.activeElement).toBe(container.querySelector('#settings-governance-panel-recent-audit-events input[name="action"]'))
    expect(accessRail.querySelector('[data-setting-entry="access.governance.audit"]')?.classList.contains('selected')).toBe(true)

    const helpTab = Array.from(accessRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(t => t.textContent?.trim() === 'Help')!
    await act(async () => { helpTab.click() })
    expect(accessRail.querySelector('[data-testid="settings-field-help"]')?.textContent).toContain('access.governance.audit')

    const detailsTab = Array.from(accessRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(t => t.textContent?.trim() === 'Details')!
    await act(async () => { detailsTab.click() })
    expect(accessRail.querySelector('.settings-companion-card .settings-help-kv')?.textContent).toContain('Development Mode')
    expect(accessRail.querySelector('.settings-help-card')).toBeNull()

    // Delayed getAuthEffectiveAccess on project.redaction_rules with 0 custom rules also waits before focusing Add Rule.
    seedProjectCatalog([{ id: 'project-1', name: 'Checkout', settings: {}, created_at: '', updated_at: '' }])
    let resolveRedactionAccess!: (value: unknown) => void
    apiMock.getAuthEffectiveAccess.mockReturnValue(new Promise(resolve => { resolveRedactionAccess = resolve }))
    const onFocusHandledRedaction = vi.fn()

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          key="redaction-delayed"
          destinationId="redaction"
          theme="dark"
          onThemeChange={vi.fn()}
          focusRequest={{ destination: 'redaction', control: 'field-jump:project.redaction_rules' }}
          onFocusHandled={onFocusHandledRedaction}
        />,
      )
    })
    await flushPromises()
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(onFocusHandledRedaction).not.toHaveBeenCalled()

    await act(async () => {
      resolveRedactionAccess({
        enabled: true,
        authenticated: true,
        project_id: 'project-1',
        resources: [
          {
            id: 'system_configuration',
            name: 'System Configuration',
            description: '',
            operations: [
              { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'project' },
            ],
          },
        ],
      })
    })
    await flushPromises()
    await flushPromises()
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })

    expect(onFocusHandledRedaction).toHaveBeenCalledTimes(1)
    expect(document.activeElement).toBe(findButton('Add Rule'))
  })

  it('uses unfiltered allProjects for Governance audit while keeping Projects catalog domain-scoped, and scopes AccessNavigation for view_audit-only', async () => {
    const activeDomainProject: Project = { id: 'project-1', domain_id: 'domain-1', name: 'Checkout', created_at: '', updated_at: '' }
    const otherDomainProject: Project = { id: 'project-2', domain_id: 'domain-2', name: 'Billing Core', created_at: '', updated_at: '' }
    seedProjectCatalog([activeDomainProject])
    apiMock.listAuthAuditEvents.mockResolvedValue({
      events: [
        {
          id: 'evt-cross-domain',
          created_at: '2026-11-19T12:00:00Z',
          actor_subject: 'sys-admin',
          actor_type: 'user',
          domain_id: 'domain-2',
          project_id: 'project-2',
          action: 'project.update',
          resource_type: 'project',
          resource_id: 'project-2',
          status: 'success',
          details: { quota_vusers: 500 },
        },
      ],
      count: 1,
      limit: 50,
      offset: 0,
    })

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          destinationId="audit"
          theme="dark"
          onThemeChange={vi.fn()}
          allProjects={[activeDomainProject, otherDomainProject]}
          domains={[
            { id: 'domain-1', name: 'Storefront', created_at: '', updated_at: '' },
            { id: 'domain-2', name: 'Finance', created_at: '', updated_at: '' },
          ]}
          activeDomain={{ id: 'domain-1', name: 'Storefront', created_at: '', updated_at: '' }}
        />,
      )
    })
    await flushPromises()
    await flushPromises()

    const auditPanel = container.querySelector('#settings-governance-panel-recent-audit-events')!
    const projectFilterSelect = auditPanel.querySelector<HTMLSelectElement>('select[name="project_id"]')!
    expect(Array.from(projectFilterSelect.options).map(o => o.textContent)).toContain('Billing Core')
    expect(auditPanel.textContent).toContain('Finance / Billing Core')
    expect(auditPanel.textContent).toContain('project/project-2')
    expect(auditPanel.textContent).toContain('quota_vusers: 500')

    const auditRail = container.querySelector('[data-testid="access-right-rail"]')!
    const detailsTab = Array.from(auditRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.trim() === 'Details')!
    await act(async () => { detailsTab.click() })
    const selectedDetailsCard = auditRail.querySelector('[aria-label="Selected audit event details"]')!
    expect(selectedDetailsCard.textContent).toContain('Finance / Billing Core')
    expect(selectedDetailsCard.textContent).toContain('quota_vusers: 500')
    expect(selectedDetailsCard.textContent).not.toContain('Finance / project-2')

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          destinationId="projects"
          theme="dark"
          onThemeChange={vi.fn()}
          allProjects={[activeDomainProject, otherDomainProject]}
          domains={[
            { id: 'domain-1', name: 'Storefront', created_at: '', updated_at: '' },
            { id: 'domain-2', name: 'Finance', created_at: '', updated_at: '' },
          ]}
          activeDomain={{ id: 'domain-1', name: 'Storefront', created_at: '', updated_at: '' }}
        />,
      )
    })
    await flushPromises()
    const projectsPanel = container.querySelector('#settings-section-projects')!
    expect(projectsPanel.textContent).toContain('Checkout')
    expect(projectsPanel.textContent).not.toContain('Billing Core')

    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'identity_and_audit',
          name: 'Identity, Service Accounts, and Audit',
          description: '',
          operations: [
            { id: 'view_audit', label: 'View audit events', allowed: true, grant_source: 'global' },
          ],
        },
      ],
    })
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          key="view-audit-only"
          destinationId="audit"
          theme="dark"
          onThemeChange={vi.fn()}
          authStatus={{
            enabled: true,
            authenticated: true,
            mode: 'oidc',
            user: { subject: 'auditor', display_name: 'Auditor', global_roles: [] },
          }}
        />,
      )
    })
    await flushPromises()
    await flushPromises()

    const navLabels = Array.from(container.querySelectorAll('nav[aria-label="Access administration"] :is(a, button)'))
      .map(el => el.querySelector('span')?.textContent)
    expect(navLabels).toEqual(['Project secrets', 'Governance audit'])

    // Audit initial loading shows 'Loading…' and suppresses false '0 recent events', while failures surface 'Unavailable'.
    let resolvePendingAudit!: (value: { events: unknown[]; count: number; limit: number; offset: number }) => void
    apiMock.listAuthAuditEvents.mockImplementationOnce(() => new Promise(resolve => { resolvePendingAudit = resolve }))
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          key="audit-loading-state"
          destinationId="audit"
          theme="dark"
          onThemeChange={vi.fn()}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('#settings-governance-panel-recent-audit-events .settings-manager-summary strong')?.textContent).toBe('Loading…')
    const loadingAuditRail = container.querySelector('[data-testid="access-right-rail"]')!
    const loadingConfiguredTab = Array.from(loadingAuditRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    await act(async () => { loadingConfiguredTab.click() })
    expect(loadingAuditRail.querySelector('[data-setting-entry="access.governance.audit"]')?.textContent).toContain(
      'Recent security & policy audit trail',
    )
    expect(loadingAuditRail.querySelector('[data-setting-entry="access.governance.audit"]')?.textContent).not.toContain('0 recent events')
    await act(async () => {
      resolvePendingAudit({ events: [], count: 0, limit: 50, offset: 0 })
    })
    await flushPromises()
    expect(container.querySelector('#settings-governance-panel-recent-audit-events .settings-manager-summary strong')?.textContent).toBe('0')

    apiMock.listAuthAuditEvents.mockRejectedValueOnce(new Error('audit service down'))
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          key="audit-failure-state"
          destinationId="audit"
          theme="dark"
          onThemeChange={vi.fn()}
        />,
      )
    })
    await flushPromises()
    await flushPromises()
    expect(container.querySelector('#settings-governance-panel-recent-audit-events .settings-manager-summary strong')?.textContent).toBe('Unavailable')

    // Retrying a failed Governance audit query transitions from 'Unavailable' to 'Loading…' immediately while in flight.
    let resolveRetryAudit!: (value: { events: unknown[]; count: number; limit: number; offset: number }) => void
    apiMock.listAuthAuditEvents.mockImplementationOnce(() => new Promise(resolve => { resolveRetryAudit = resolve }))
    const retryAuditBtn = findButton('Retry audit history')!
    expect(retryAuditBtn).toBeTruthy()
    await act(async () => { retryAuditBtn.click() })
    await flushPromises()
    expect(container.querySelector('#settings-governance-panel-recent-audit-events .settings-manager-summary strong')?.textContent).toBe('Loading…')
    await act(async () => {
      resolveRetryAudit({ events: [], count: 0, limit: 50, offset: 0 })
    })
    await flushPromises()
    expect(container.querySelector('#settings-governance-panel-recent-audit-events .settings-manager-summary strong')?.textContent).toBe('0')

    // Pending getAuthEffectiveAccess on destinationId="audit" shows 'Loading…' rather than '0', and denied view_audit shows 'Restricted'.
    let resolveAuditEffectiveAccess!: (value: Awaited<ReturnType<typeof apiMock.getAuthEffectiveAccess>>) => void
    apiMock.getAuthEffectiveAccess.mockReturnValue(new Promise(resolve => { resolveAuditEffectiveAccess = resolve }))
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          key="audit-access-pending-and-restricted"
          destinationId="audit"
          theme="dark"
          onThemeChange={vi.fn()}
        />,
      )
    })
    const pendingAuditPanel = container.querySelector('#settings-governance-panel-recent-audit-events')!
    expect(pendingAuditPanel.querySelector('.settings-manager-summary strong')?.textContent).toBe('Loading…')
    expect(pendingAuditPanel.textContent).toContain('Checking permissions…')
    expect(pendingAuditPanel.textContent).not.toContain('Audit queries are restricted')
    expect(pendingAuditPanel.textContent).not.toContain('Restricted')
    await act(async () => {
      resolveAuditEffectiveAccess({
        enabled: true,
        authenticated: true,
        project_id: 'project-1',
        resources: [
          {
            id: 'identity_and_audit',
            name: 'Identity, Service Accounts, and Audit',
            description: '',
            operations: [{ id: 'view_audit', label: 'View audit events', allowed: false }],
          },
        ],
      })
    })
    await flushPromises()
    await flushPromises()
    expect(pendingAuditPanel.querySelector('.settings-manager-summary strong')?.textContent).toBe('Restricted')
    expect(pendingAuditPanel.textContent).toContain('Audit queries are restricted for your current role.')

    // People-only roles disable Related workspaces -> Access & Security mid-load, then route via onOpenAccessView('users') and hide Governance audit from Settings search.
    let resolvePeopleOnlyAccess!: (value: Awaited<ReturnType<typeof apiMock.getAuthEffectiveAccess>>) => void
    apiMock.getAuthEffectiveAccess.mockReturnValue(new Promise(resolve => { resolvePeopleOnlyAccess = resolve }))
    const onOpenAccessViewPeopleOnly = vi.fn()
    const onDestinationChangePeopleOnly = vi.fn()
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage
          key="people-only-nav"
          destinationId="projects"
          theme="dark"
          onThemeChange={vi.fn()}
          onOpenAccessView={onOpenAccessViewPeopleOnly}
          onDestinationChange={onDestinationChangePeopleOnly}
        />,
      )
    })
    const accessSecurityLoadingBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('#settings-task-navigation .settings-nav-related button'))
      .find(btn => btn.textContent?.includes('Access & Security'))!
    expect(accessSecurityLoadingBtn.disabled).toBe(true)
    await act(async () => { accessSecurityLoadingBtn.click() })
    expect(onOpenAccessViewPeopleOnly).not.toHaveBeenCalled()

    await act(async () => {
      resolvePeopleOnlyAccess({
        enabled: true,
        authenticated: true,
        project_id: 'project-1',
        resources: [
          {
            id: 'system_configuration',
            name: 'System Configuration',
            description: '',
            operations: [{ id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' }],
          },
          {
            id: 'identity_and_audit',
            name: 'Identity, Service Accounts, and Audit',
            description: '',
            operations: [{ id: 'manage_user_bindings', label: 'Manage user bindings', allowed: true, grant_source: 'domain' }],
          },
        ],
      })
    })
    await flushPromises()
    await flushPromises()
    const accessSecurityBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('#settings-task-navigation .settings-nav-related button'))
      .find(btn => btn.textContent?.includes('Access & Security'))!
    expect(accessSecurityBtn.disabled).toBe(false)
    await act(async () => { accessSecurityBtn.click() })
    expect(onOpenAccessViewPeopleOnly).toHaveBeenCalledWith('users')
    expect(onDestinationChangePeopleOnly).not.toHaveBeenCalled()

    const searchInput = container.querySelector<HTMLInputElement>('#settings-task-navigation input[type="search"]')!
    await setFieldValue(searchInput, 'Governance audit')
    expect(container.querySelector('#settings-task-navigation')?.textContent).toContain('No settings match.')
  })

  it('displays redacted notification webhook URLs read-only with non-admin hint without raising validation errors', async () => {
    const baseSettings = await apiMock.getSystemSettings()
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system settings', allowed: false, grant_source: 'none' },
          ],
        },
        {
          id: 'projects_and_governance',
          name: 'Projects and Governance',
          description: '',
          operations: [{ id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'project' }],
        },
      ],
    })
    apiMock.getSystemSettings.mockResolvedValue({
      ...baseSettings,
      notifications: {
        webhooks: [
          {
            name: 'Ops Teams',
            enabled: true,
            url: 'https://outlook.office.com/[redacted]',
            url_redacted: true,
            format: 'teams',
            events: ['test_failed'],
          },
        ],
      },
    })

    await act(async () => {
      renderWithSettingsTopbar(root, <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="notifications" onDestinationChange={vi.fn()} />)
    })
    await flushPromises()
    await flushPromises()

    const panel = container.querySelector('#settings-integrations-panel-notifications')!
    const fieldset = panel.closest('fieldset') as HTMLFieldSetElement
    expect(fieldset.disabled).toBe(true)

    const urlField = panel.querySelector('[data-setting-field="notifications.webhooks.url"]')!
    const urlInput = urlField.querySelector('input') as HTMLInputElement
    expect(urlInput.value).toBe('https://outlook.office.com/[redacted]')
    expect(urlInput.getAttribute('aria-invalid')).toBeNull()

    const descId = urlInput.getAttribute('aria-describedby')
    expect(descId).toBeTruthy()
    const descEl = document.getElementById(descId!)
    expect(descEl?.textContent).toBe('Destination URL path and query are hidden for non-administrators.')
    expect(panel.querySelectorAll('.settings-field-error')).toHaveLength(0)

    const saveBtn = Array.from(container.querySelectorAll('button')).find(
      button => button.textContent?.trim() === 'Save pending settings' || button.getAttribute('aria-label') === 'Save pending settings',
    ) as HTMLButtonElement | undefined
    expect(saveBtn === undefined || saveBtn.disabled).toBe(true)
  })

  it('gives Return to Fleet monitoring type="button", dedupes #/fleet returnTo, and keeps library/dashboards enabled for non-system-admins', async () => {
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="pools" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    const fleetBtn = findButton('Return to Fleet monitoring')
    expect(fleetBtn).toBeTruthy()
    expect(fleetBtn?.getAttribute('type')).toBe('button')

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="pools" returnTo="#/fleet" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    expect(findButton('Return to Fleet monitoring')).toBeUndefined()

    await act(async () => root.unmount())
    root = createRoot(container)
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system settings', allowed: false, grant_source: 'none' },
          ],
        },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="federation" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    await flushPromises()
    const libraryPanel = container.querySelector('#settings-integrations-panel-library')!
    expect(libraryPanel.closest('fieldset[disabled]')).toBeNull()
    expect(libraryPanel.textContent).toContain('System administrator permission is required')
    const libraryButtons = Array.from(libraryPanel.querySelectorAll('button'))
    expect(libraryButtons.find(btn => btn.textContent?.trim() === 'Refresh')?.disabled).toBe(false)
    expect(libraryButtons.find(btn => btn.textContent?.trim() === 'New Remote')?.disabled).toBe(true)
    expect(libraryButtons.find(btn => /Add Remote|Save Remote/.test(btn.textContent?.trim() || ''))?.disabled).toBe(true)
    const remoteNameInput = Array.from(libraryPanel.querySelectorAll('label')).find(label => label.querySelector('span')?.textContent?.trim() === 'Remote Name')?.querySelector('input')
    expect(remoteNameInput?.disabled).toBe(true)

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="dashboards" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    const dashboardsPanel = container.querySelector('#settings-integrations-panel-dashboards')!
    expect(dashboardsPanel.closest('fieldset[disabled]')).toBeNull()
    expect(dashboardsPanel.textContent).toContain('can view and test imported dashboards, but cannot import or change them')
    const dashboardButtons = Array.from(dashboardsPanel.querySelectorAll('button')).map(btn => btn.textContent?.trim())
    expect(dashboardButtons).not.toContain('Fetch')
    expect(dashboardButtons).not.toContain('Delete')
  })

  it('disables all four project limit inputs without manage_projects and clears Entra auth drafts on mode switch', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system settings', allowed: true, grant_source: 'global' },
          ],
        },
        {
          id: 'projects_and_governance',
          name: 'Projects and Governance',
          description: '',
          operations: [
            { id: 'manage_projects', label: 'Manage projects', allowed: false, grant_source: 'none' },
          ],
        },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="limits" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    await flushPromises()

    expect(container.querySelector<HTMLInputElement>('input[aria-label="Project Max Concurrent Tests"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Project Max VUsers"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Project Max VUsers Per Test"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Project Max Test Duration (minutes)"]')?.disabled).toBe(true)

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="authentication" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()

    const modeSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Access Control Mode"]')!
    await setFieldValue(modeSelect, 'oidc')
    const entraBtn = findButton('Microsoft Entra ID OIDC')
    expect(entraBtn).toBeTruthy()
    await act(async () => entraBtn?.click())
    const sessionInput = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Session lifetime (seconds)'))!
      .querySelector('input')!
    await setFieldValue(sessionInput, '')
    expect(container.textContent).toContain('Session lifetime (seconds) is required.')

    await act(async () => findButton('Generic OIDC')?.click())
    expect(container.textContent).not.toContain('Session lifetime (seconds) is required.')

    await act(async () => findButton('Microsoft Entra ID OIDC')?.click())
    const sessionInputAgain = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Session lifetime (seconds)'))!
      .querySelector('input')!
    await setFieldValue(sessionInputAgain, '')
    expect(container.textContent).toContain('Session lifetime (seconds) is required.')

    await setFieldValue(modeSelect, 'trusted_headers')
    expect(container.textContent).not.toContain('Session lifetime (seconds) is required.')
  })

  it('disables global GitHub config on loadFailed for sysadmins and surfaces Unavailable in AccessRightRail for view_system', async () => {
    apiMock.getSystemSettings.mockRejectedValue(new Error('Service unavailable'))

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="github" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    await flushPromises()

    const githubPanel = container.querySelector('#settings-integrations-panel-github')!
    const enableGithub = githubPanel.querySelector<HTMLInputElement>('input[type="checkbox"]')!
    expect(enableGithub.disabled).toBe(true)

    await act(async () => root.unmount())
    root = createRoot(container)
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system settings', allowed: false, grant_source: 'none' },
          ],
        },
      ],
    })

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="authentication" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    await flushPromises()

    const accessRail = container.querySelector('[data-testid="access-right-rail"]')!
    const configuredTab = Array.from(accessRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    await act(async () => configuredTab.click())
    expect(accessRail.textContent).toContain('Deployment settings could not be loaded')

    await act(async () => root.unmount())
    root = createRoot(container)
    let resolveAccess!: (value: unknown) => void
    apiMock.getAuthEffectiveAccess.mockReturnValue(new Promise(resolve => { resolveAccess = resolve }))
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="authentication" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    const pendingRail = container.querySelector('[data-testid="access-right-rail"]')!
    const pendingConfiguredTab = Array.from(pendingRail.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Configured'))!
    await act(async () => pendingConfiguredTab.click())
    expect(pendingRail.textContent).toContain('Loading deployment settings')
    expect(pendingRail.textContent).not.toContain('System admin required for policy edit')

    await act(async () => {
      resolveAccess({
        enabled: true,
        authenticated: true,
        project_id: 'project-1',
        resources: [
          {
            id: 'system_configuration',
            name: 'System Configuration',
            description: '',
            operations: [
              { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
              { id: 'manage_system', label: 'Manage system settings', allowed: true, grant_source: 'global' },
            ],
          },
        ],
      })
    })
    await flushPromises()
  })

  it('validates Entra Graph refresh interval bounds and restores valid interval when Graph is disabled', async () => {
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="authentication" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()

    const modeSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Access Control Mode"]')!
    await setFieldValue(modeSelect, 'oidc')
    await act(async () => findButton('Microsoft Entra ID OIDC')?.click())

    const graphToggle = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Enable Microsoft Graph'))!
      .querySelector('input[type="checkbox"]') as HTMLInputElement
    await act(async () => graphToggle.click())

    const intervalInput = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Graph refresh interval (seconds)'))!
      .querySelector('input')!
    await setFieldValue(intervalInput, '100')
    expect(container.textContent).toContain('Graph refresh interval must be 0 to disable or an integer between 300 and 7200 seconds.')

    await act(async () => graphToggle.click())
    expect(container.textContent).not.toContain('Graph refresh interval must be 0 to disable or an integer between 300 and 7200 seconds.')
  })

  it('hides monitor-source adoption from project editors on dashboards and re-evaluates permissions on project switch', async () => {
    const project1: Project = { id: 'project-1', name: 'Customer Portal', created_at: '', updated_at: '' }
    const project2: Project = { id: 'project-2', name: 'Billing API', created_at: '', updated_at: '' }
    seedProjectCatalog([project1, project2])
    projectContextMock.activeProject = project1

    apiMock.getAuthEffectiveAccess.mockImplementation(async (projectId?: string) => ({
      enabled: true,
      authenticated: true,
      project_id: projectId,
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system settings', allowed: false, grant_source: 'none' },
          ],
        },
        {
          id: 'scripts_and_assets',
          name: 'Scripts and Assets',
          description: '',
          operations: [
            { id: 'manage_scripts', label: 'Manage scripts', allowed: projectId === 'project-1', grant_source: projectId === 'project-1' ? 'project' : 'none' },
          ],
        },
        {
          id: 'projects_and_governance',
          name: 'Projects and Governance',
          description: '',
          operations: [
            { id: 'manage_projects', label: 'Manage projects', allowed: false, grant_source: 'none' },
          ],
        },
      ],
    }))

    vi.stubGlobal('fetch', vi.fn(async (input: unknown) => {
      const url = typeof input === 'string' ? input : String((input as { url?: string })?.url ?? input)
      const body = url.includes('/monitoring/dashboards')
        ? {
            dashboards: [
              { id: 'dash-1', project_id: url.includes('project-2') ? 'project-2' : 'project-1', name: 'Traffic', enabled: true, panels: [], bindings: { env: 'prod' } },
            ],
            count: 1,
          }
        : {}
      return {
        ok: true,
        status: 200,
        statusText: 'OK',
        headers: new Headers({ 'content-type': 'application/json' }),
        json: async () => body,
        text: async () => JSON.stringify(body),
      } as unknown as Response
    }))

    try {
      await act(async () => {
        renderWithSettingsTopbar(
          root,
          <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="dashboards" onDestinationChange={vi.fn()} />,
        )
      })
      await flushPromises()
      await flushPromises()

      const dashboardsPanel = container.querySelector('#settings-integrations-panel-dashboards')!
      let buttonLabels = Array.from(dashboardsPanel.querySelectorAll('button')).map(btn => btn.textContent?.trim())
      expect(buttonLabels).toContain('Fetch')
      expect(buttonLabels).toContain('Edit bindings')
      expect(buttonLabels).toContain('Delete')
      expect(buttonLabels).not.toContain('Create Prometheus monitor source')

      const projectSelect = dashboardsPanel.querySelector<HTMLSelectElement>('select[aria-label="Dashboard import project"]')!
      await setFieldValue(projectSelect, 'project-2')
      await flushPromises()
      await flushPromises()

      expect(apiMock.getAuthEffectiveAccess).toHaveBeenCalledWith('project-2', expect.anything())
      expect(dashboardsPanel.textContent).toContain('can view and test imported dashboards, but cannot import or change them')
      buttonLabels = Array.from(dashboardsPanel.querySelectorAll('button')).map(btn => btn.textContent?.trim())
      expect(buttonLabels).not.toContain('Fetch')
      expect(buttonLabels).not.toContain('Edit bindings')
      expect(buttonLabels).not.toContain('Delete')
      expect(buttonLabels).not.toContain('Create Prometheus monitor source')
      expect(buttonLabels).toContain('Test now')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('keeps LibraryFederationPanel editable for system admins even when system settings fail to load', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [
        {
          id: 'system_configuration',
          name: 'System Configuration',
          description: '',
          operations: [
            { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
            { id: 'manage_system', label: 'Manage system settings', allowed: true, grant_source: 'global' },
          ],
        },
      ],
    })
    apiMock.getSystemSettings.mockRejectedValue(new ApiError('settings unavailable', 503))

    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="federation" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    await flushPromises()

    const libraryPanel = container.querySelector('#settings-integrations-panel-library')!
    expect(libraryPanel.textContent).not.toContain('System administrator permission is required')
    const newRemoteBtn = Array.from(libraryPanel.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'New Remote') as HTMLButtonElement | undefined
    expect(newRemoteBtn?.disabled).toBe(false)
  })

  it('expands a collapsed Settings right rail and opens Details when DatabaseBrowserPage opens a row detail', async () => {
    window.localStorage.setItem('apexload.settings.rightRailCollapsed', 'true')
    await act(async () => {
      renderWithSettingsTopbar(
        root,
        <SettingsPage theme="dark" onThemeChange={vi.fn()} destinationId="database" onDestinationChange={vi.fn()} />,
      )
    })
    await flushPromises()
    await flushPromises()

    const layout = container.querySelector('.settings-tabbed-layout')!
    expect(layout.classList.contains('right-rail-collapsed')).toBe(true)
    expect(container.querySelector('[data-testid="settings-right-rail"]')).toBeNull()

    const openBtn = container.querySelector<HTMLButtonElement>('[data-testid="database-open-row-detail"]')!
    await act(async () => { openBtn.click() })
    await flushPromises()

    expect(layout.classList.contains('right-rail-collapsed')).toBe(false)
    expect(window.localStorage.getItem('apexload.settings.rightRailCollapsed')).toBe('false')
    const rail = container.querySelector('[data-testid="settings-right-rail"]')!
    expect(rail).toBeTruthy()
    expect(rail.querySelector('[data-testid="settings-panel-details"]')?.textContent).toContain('Row details: sample row')
  })
})

function findButton(label: string) {
  return Array.from(document.querySelectorAll('button')).find(button => (
    button.textContent?.trim() === label || button.getAttribute('aria-label') === label
  )) as HTMLButtonElement | undefined
}

function findSettingsSubnavButton(root: Element, label: string) {
  return Array.from(root.querySelectorAll('.settings-subnav-item')).find(button => (
    button.querySelector('.settings-subnav-label')?.textContent === label
  )) as HTMLButtonElement | undefined
}

function findGeneralSubnavButton(root: Element, label: string) {
  return findSettingsSubnavButton(root, label)
}

async function selectTopLevelSettingsTab(label: string) {
  const destinationLabels: Record<string, string> = { General: 'Controller & runtime', 'Performance thresholds': 'Alert & stop policies', 'Capacity planning': 'Capacity source', Domains: 'Domains & placement defaults', 'Projects & compliance': 'Projects', 'Applications & releases': 'Applications & releases', Integrations: 'Library federation', 'Feature access': 'Domain feature policy' }
  const name = destinationLabels[label] || label
  // Entries owned by another page carry an "Opens …" cue after their title.
  const button = findButton(name) || Array.from(document.querySelectorAll<HTMLButtonElement>('nav button')).find(item => item.firstChild?.textContent === name && item.querySelector('.settings-nav-elsewhere'))
  expect(button).toBeTruthy()
  if (!button) return
  await act(async () => {
    button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
}

async function selectSettingsSubnav(root: Element, label: string) {
  const button = findSettingsSubnavButton(root, label)
  expect(button).toBeTruthy()
  if (!button) return
  await act(async () => {
    button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
  expect(button.getAttribute('aria-selected')).toBe('true')
}

async function selectGeneralSubnav(root: Element, label: string) {
  await selectSettingsSubnav(root, label)
}

function findSettingInput(root: Element, label: string) {
  const rows = Array.from(root.querySelectorAll('.setting-row'))
  const row = rows.find(item => item.textContent?.includes(label))
  return row?.querySelector('input') as HTMLInputElement | null
}

function findSettingSelect(root: Element, label: string) {
  const rows = Array.from(root.querySelectorAll('.setting-row'))
  const row = rows.find(item => item.textContent?.includes(label))
  return row?.querySelector('select') as HTMLSelectElement | null
}

async function setFieldValue(element: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement, value: string) {
  await act(async () => {
    const prototype = Object.getPrototypeOf(element)
    const descriptor = Object.getOwnPropertyDescriptor(prototype, 'value')
    descriptor?.set?.call(element, value)
    element.dispatchEvent(new Event('input', { bubbles: true }))
    element.dispatchEvent(new Event('change', { bubbles: true }))
    element.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
  })
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
  })
}
