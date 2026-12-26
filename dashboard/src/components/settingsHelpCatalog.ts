import { metricSlaDefaultsSummary } from './metricSlaModel'
import { contextualHelpHash } from '../contextualHelp'
import { THEME_OPTIONS, type DashboardThemePreference } from '../hooks/useDashboardTheme'
import type { PersonalPreferences } from '../hooks/usePersonalPreferences'
import type { DashboardSystemSettings, Domain, Project } from '../types'
import {
  formatAuthMode,
  formatAuthScopes,
  formatSchedulePolicyLabel,
  normalizeProjectRedactionRules,
  toDraftRedactionRules,
  type DraftRedactionRule,
} from './settingsPageFormatters'
import {
  DEFAULT_SETTINGS,
  normalizeAIAgentProviderId,
  splitListDraft,
  TELEMETRY_BUDGET_DEFAULTS,
  type TelemetryBudgetKey,
} from './settingsPageModel'
import {
  destinationTitle,
  settingsDestination,
  settingsOwner,
} from './settingsNavigation'

export type SettingsHelpScopeLabel =
  | 'Entire deployment'
  | 'Active domain'
  | 'Active project'
  | 'This browser only'

export interface SelectedSettingTarget {
  key: string
  rowIndex?: number
}

export interface SettingsDestinationHelp {
  id: string
  title: string
  summary: string
  implications: string
  selectableFieldsHint: boolean
  docsHref?: string
}

export interface SettingsFieldOptionHelp {
  value: string
  label: string
  description: string
}

export interface SettingsFieldHelp {
  key: string
  label: string
  destinationId: string
  scopeLabel: SettingsHelpScopeLabel
  bounds?: string
  restartRequired?: boolean
  sensitive?: boolean
  whatItDoes: string
  implications?: string
  options?: readonly SettingsFieldOptionHelp[]
}

export interface ResolvedSettingValueDetails {
  currentValueText: string
  savedValueText?: string
  defaultValueText?: string
  activeOptionValue?: string
  unsaved: boolean
  nonDefault: boolean
}

export interface SettingsValueResolutionContext {
  deploymentState?: 'loading' | 'unavailable' | 'restricted'
  deploymentRestricted?: boolean
  settings?: DashboardSystemSettings
  savedSettings?: DashboardSystemSettings
  capacityFieldDrafts?: Record<string, string>
  selectedDomain?: Domain | null
  domainDraftName?: string
  domainDraftDescription?: string
  selectedProject?: Project | null
  projectDraftName?: string
  projectDraftMaxConcurrentTests?: string
  projectDraftMaxVUsers?: string
  projectDraftMaxVUsersPerTest?: string
  projectDraftMaxTestDurationMinutes?: string
  projectDraftRules?: DraftRedactionRule[]
  poolQuotaDraftDirty?: boolean
  projectDraftGitHubEnabled?: boolean
  projectDraftGitHubAllowedRepos?: string
  projectDraftGitHubAllowedBranches?: string
  projectDraftGitHubPathTemplate?: string
  projectDraftGitHubDefaultRepo?: string
  projectDraftGitHubDefaultBranch?: string
  projectDraftGitHubSyncDirectory?: string
  projectDraftGitHubAutomationIdentity?: string
  projectDraftGitHubAppInstallation?: string
  projectDraftGitHubRequirePR?: boolean
  projectDraftGitHubAllowDirect?: boolean
  projectDraftGitHubAllowImport?: boolean
  projectDraftGitHubAllowPush?: boolean
  projectDraftGitHubBulkSync?: boolean
  projectDraftGitHubAutoSync?: boolean
  projectDraftGitHubChecks?: boolean
  theme?: DashboardThemePreference
  personalPreferences?: PersonalPreferences
  wordWrap?: boolean
  desktopNotificationsEnabled?: boolean
}

const destinationDocsHref = (id: string): string | undefined => {
  const owner = settingsOwner(id)
  if (owner === 'shared-assets') return undefined
  return contextualHelpHash({ page: owner === 'access' ? 'access' : 'settings', setting: id })
}

const makeDestinationHelp = (
  id: string,
  title: string,
  summary: string,
  implications: string,
  selectableFieldsHint: boolean,
  docsHref?: string,
): SettingsDestinationHelp => ({
  id,
  title,
  summary,
  implications,
  selectableFieldsHint,
  docsHref,
})

const PERSONAL_SECTION_TITLES: Record<string, string> = {
  'personal-appearance': 'Appearance',
  'personal-workspace': 'Tables & editor',
  'personal-notifications': 'Notifications',
  'personal-account': 'Account',
}

export const SETTINGS_DESTINATION_HELP: Readonly<Record<string, SettingsDestinationHelp>> = {
  preferences: makeDestinationHelp(
    'preferences',
    destinationTitle('preferences'),
    'Personalize dashboard theme, reduced motion, default table page size, editor line wrapping, and desktop run notifications for this browser.',
    'Changes save immediately in browser storage on this device and never modify team or deployment configuration.',
    true,
    destinationDocsHref('preferences'),
  ),
  'personal-appearance': makeDestinationHelp(
    'personal-appearance',
    PERSONAL_SECTION_TITLES['personal-appearance'],
    'Choose the color theme and motion behavior used by this browser session.',
    'Changes apply immediately in this browser and follow device accessibility settings when set to follow your system.',
    true,
    '#/docs?guide=user-guide&article=shared-assets&section=settings-reference',
  ),
  'personal-workspace': makeDestinationHelp(
    'personal-workspace',
    PERSONAL_SECTION_TITLES['personal-workspace'],
    'Set your default table density and script editor line wrapping for this browser.',
    'Server-paged tables keep their own controls; word wrap affects display only and never modifies saved script content.',
    true,
    '#/docs?guide=user-guide&article=shared-assets&section=settings-reference',
  ),
  'personal-notifications': makeDestinationHelp(
    'personal-notifications',
    PERSONAL_SECTION_TITLES['personal-notifications'],
    'Control native test-outcome notifications in the desktop shell or inspect where live status appears in the web app.',
    'Team webhook and email routing remain managed by administrators across the deployment.',
    true,
    '#/docs?guide=user-guide&article=shared-assets&section=settings-reference',
  ),
  'personal-account': makeDestinationHelp(
    'personal-account',
    PERSONAL_SECTION_TITLES['personal-account'],
    'Review the signed-in display name, email address, and identity provider reported for this session.',
    'User profile attributes and role assignments are managed by your organization or deployment administrator.',
    false,
    '#/docs?guide=user-guide&article=shared-assets&section=settings-reference',
  ),
  domains: makeDestinationHelp(
    'domains',
    destinationTitle('domains'),
    'Create, rename, select, or delete tenancy domains and configure domain placement defaults where permitted.',
    'The default domain and any domain with existing projects cannot be deleted. Switching domains changes which project catalog is active.',
    true,
    destinationDocsHref('domains'),
  ),
  projects: makeDestinationHelp(
    'projects',
    destinationTitle('projects'),
    'Browse, create, rename, or delete projects within the active domain.',
    'Deleting a project removes its applications, releases, scenarios, scripts, and test results. Active test runs may block deletion.',
    true,
    destinationDocsHref('projects'),
  ),
  applications: makeDestinationHelp(
    'applications',
    destinationTitle('applications'),
    'Manage applications in the active project along with their release catalog, archival state, and application secrets link.',
    'Archived releases remain visible for historical traceability but cannot launch new test runs.',
    false,
    destinationDocsHref('applications'),
  ),
  limits: makeDestinationHelp(
    'limits',
    destinationTitle('limits'),
    'Enforce optional project-level caps on concurrent tests, total VUsers, per-test VUsers, test duration, and per-pool quotas.',
    'Runs exceeding these caps are rejected before execution begins. Leave fields blank or 0 to avoid imposing a project-level limit.',
    true,
    destinationDocsHref('limits'),
  ),
  analysis: makeDestinationHelp(
    'analysis',
    destinationTitle('analysis'),
    'Configure project-level root-cause analysis thresholds and telemetry evidence expectations.',
    'Saved changes apply inside this panel immediately and affect subsequent run diagnostics and acceptance checks.',
    false,
    destinationDocsHref('analysis'),
  ),
  'analysis-policies': makeDestinationHelp(
    'analysis-policies',
    destinationTitle('analysis-policies'),
    'Author project policies for browser and user-journey diagnostics across future test runs.',
    'Draft edits are guarded inside this panel until saved; existing archived reports retain the policies active when they ran.',
    false,
    destinationDocsHref('analysis-policies'),
  ),
  'github-policy': makeDestinationHelp(
    'github-policy',
    destinationTitle('github-policy'),
    'Restrict which GitHub repositories, branches, paths, and push or pull-request workflows the selected project allows.',
    'Works alongside the deployment GitHub connection; saving project governance commits only this project’s policy rules.',
    true,
    destinationDocsHref('github-policy'),
  ),
  usage: makeDestinationHelp(
    'usage',
    destinationTitle('usage'),
    'Inspect project chargeback rollups, capture durable usage snapshots, check entitlement headroom, and export usage CSVs.',
    'Read-only rollup with explicit snapshot capture actions; scheduled automatic capture cadence is set in Controller & runtime.',
    false,
    destinationDocsHref('usage'),
  ),
  'elk-capture': makeDestinationHelp(
    'elk-capture',
    destinationTitle('elk-capture'),
    'Register project-scoped Elasticsearch or OpenSearch clusters captured as telemetry evidence during test runs.',
    'Connections are saved directly in this card and require private-network approval permissions when targeting internal addresses.',
    false,
    destinationDocsHref('elk-capture'),
  ),
  'dynatrace-capture': makeDestinationHelp(
    'dynatrace-capture',
    destinationTitle('dynatrace-capture'),
    'Connect project-scoped Dynatrace environments for automated problem, metric, and event evidence capture during tests.',
    'Connections persist immediately inside this card and can be attached to scenarios in the active project.',
    false,
    destinationDocsHref('dynatrace-capture'),
  ),
  'prometheus-capture': makeDestinationHelp(
    'prometheus-capture',
    destinationTitle('prometheus-capture'),
    'Manage project-scoped Prometheus targets used to collect target-system metrics alongside load tests.',
    'Configured here per project, separate from deployment-wide APEX platform graph settings.',
    false,
    destinationDocsHref('prometheus-capture'),
  ),
  dashboards: makeDestinationHelp(
    'dashboards',
    destinationTitle('dashboards'),
    'Import Grafana dashboards backed by deployment Grafana or Prometheus connections into the active project.',
    'Requires at least one saved Grafana or Prometheus connection in Connections before importing panels.',
    false,
    destinationDocsHref('dashboards'),
  ),
  confluence: makeDestinationHelp(
    'confluence',
    destinationTitle('confluence'),
    'Configure project Confluence spaces and credentials for publishing completed run reports.',
    'Connections save independently in this panel and appear as publishing destinations inside run reports.',
    false,
    destinationDocsHref('confluence'),
  ),
  federation: makeDestinationHelp(
    'federation',
    destinationTitle('federation'),
    'Connect external script library sources and inspect federated synchronization across projects, applications, and releases.',
    'Federation operations save and run directly from this panel without using the pending deployment draft bar.',
    false,
    destinationDocsHref('federation'),
  ),
  platform: makeDestinationHelp(
    'platform',
    destinationTitle('platform'),
    'Configure controller listener endpoint, concurrent test ceiling, metrics push interval, usage snapshot cadence, desktop client promotion, and client downloads.',
    'Changing API Endpoint requires restarting the controller process. Factory reset at the bottom immediately overwrites all deployment settings.',
    true,
    destinationDocsHref('platform'),
  ),
  retention: makeDestinationHelp(
    'retention',
    destinationTitle('retention'),
    'Set archive retention policies, default and HAR retention windows, and the browser HAR artifact storage path, then dry-run or apply pruning on demand.',
    'Run archives and HAR files are pruned only when someone runs Apply Retention. Device videos, screenshots and device logs are different: APEX checks every hour and deletes them once Device evidence retention days have passed, even when Retention Enabled is off. Save pending retention edits before running Plan Retention or Apply Retention; applied pruning permanently removes expired archives.',
    true,
    destinationDocsHref('retention'),
  ),
  entitlements: makeDestinationHelp(
    'entitlements',
    destinationTitle('entitlements'),
    'Inspect the active license edition, unlocked protocol bundles, capacity entitlements, and real-time consumption.',
    'Read-only deployment summary driven by the controller entitlement configuration.',
    false,
    destinationDocsHref('entitlements'),
  ),
  controllers: makeDestinationHelp(
    'controllers',
    destinationTitle('controllers'),
    'Inspect live controller instances, assigned execution slots, accepting/saturated state, wrapping-key health, and load telemetry.',
    'System administrators only. Inspect live controller instances and manage manual slot drains and controller autoscaling thresholds in the panel below.',
    false,
    destinationDocsHref('controllers'),
  ),
  database: makeDestinationHelp(
    'database',
    destinationTitle('database'),
    "Read the controller's own SQLite or PostgreSQL tables, grouped by product area, with links between related rows.",
    'Read-only and for system administrators. Secrets, keys and token hashes show only their size, every view is recorded in the audit trail, and the controller must set APEXLOAD_DB_BROWSER_ENABLED=true (the desktop app has it on).',
    false,
    destinationDocsHref('database'),
  ),
  thresholds: makeDestinationHelp(
    'thresholds',
    destinationTitle('thresholds'),
    'Define deployment-wide live alert and stop thresholds, network phase percentile rules, fleet free-slot alert thresholds, and telemetry pipeline latency budgets.',
    'Error-rate and P99 stop thresholds can abort active runs automatically. Telemetry budgets (except browser render lag) govern telemetry health status.',
    true,
    destinationDocsHref('thresholds'),
  ),
  'metric-slas': makeDestinationHelp(
    'metric-slas',
    destinationTitle('metric-slas'),
    'Set deployment-wide pass/fail limits on route latency and monitored metrics. Each one is judged when a run ends and shown in the run report; scenarios inherit, override or turn off each default.',
    'A fail-severity default that a run reports but cannot judge makes that run Inconclusive, in every project. Metric SLAs never alert or stop a run; use Alert & stop policies for that.',
    true,
    destinationDocsHref('metric-slas'),
  ),
  notifications: makeDestinationHelp(
    'notifications',
    destinationTitle('notifications'),
    'Manage outbound notification webhook targets across Slack, Microsoft Teams, Dynatrace Events, Grafana annotations, and CloudEvents.',
    'Webhook secrets are write-only and hidden after saving. Changing URL or format clears a stored token marker until a fresh token is entered.',
    true,
    destinationDocsHref('notifications'),
  ),
  'admin-support': makeDestinationHelp(
    'admin-support',
    destinationTitle('admin-support'),
    'Configure the administrator Microsoft Teams Workflows channel, Microsoft Entra bearer authentication, scrubbed diagnostic bundle retention, and triage inbox.',
    'Every Teams Workflows trigger call sends a Microsoft Entra bearer token; diagnostic log text stays inside APEX Load for system administrators only.',
    true,
    destinationDocsHref('admin-support'),
  ),
  scheduling: makeDestinationHelp(
    'scheduling',
    destinationTitle('scheduling'),
    'Set deployment default approval workflows, missed-run catch-up rules, and daily blackout or weekday availability windows for new recurring schedules.',
    'Existing schedules keep their own overrides; these defaults seed newly created schedules.',
    true,
    destinationDocsHref('scheduling'),
  ),
  capacity: makeDestinationHelp(
    'capacity',
    destinationTitle('capacity'),
    'Choose whether admission and capacity advice uses only configured generator counts or combines them with live runtime snapshots.',
    'Setting an accurate configured ceiling prevents test planning from over-promising idle load generators.',
    true,
    destinationDocsHref('capacity'),
  ),
  planning: makeDestinationHelp(
    'planning',
    destinationTitle('planning'),
    'Set headroom percentage, peak pod reservation enforcement, and baseline per-generator CPU, memory, network, and max VUsers used for sizing.',
    'Used for pre-flight sizing estimates and scenario validation; each load generator enforces its own hard process ceiling.',
    true,
    destinationDocsHref('planning'),
  ),
  allocations: makeDestinationHelp(
    'allocations',
    destinationTitle('allocations'),
    'Reserve generator capacity globally or per fleet pool for specific projects, continuously or within scheduled windows.',
    'Always-active global reservations cannot exceed Configured Available Generators; overbooked edits are blocked before saving.',
    true,
    destinationDocsHref('allocations'),
  ),
  cloud: makeDestinationHelp(
    'cloud',
    destinationTitle('cloud'),
    'Manage asynchronous cloud compute connections and remote execution targets across AKS, ACI, ACA, and ECS Fargate.',
    'Cloud credentials and capacity backend actions are saved directly inside this resource panel.',
    false,
    destinationDocsHref('cloud'),
  ),
  clusters: makeDestinationHelp(
    'clusters',
    destinationTitle('clusters'),
    'Register external Kubernetes or AKS clusters used for distributed load generator provisioning and health monitoring.',
    'Cluster credentials and test actions save immediately in this editor.',
    false,
    destinationDocsHref('clusters'),
  ),
  pools: makeDestinationHelp(
    'pools',
    destinationTitle('pools'),
    'Create and configure named generator pools linking load generators and admission constraints to workloads.',
    'Pool lifecycle rules and quotas save directly in this editor.',
    false,
    destinationDocsHref('pools'),
  ),
  allocation: makeDestinationHelp(
    'allocation',
    destinationTitle('allocation'),
    'Assign and balance load generator allocations across pools and registered clusters.',
    'Changes committed here take effect immediately for generator placement.',
    false,
    destinationDocsHref('allocation'),
  ),
  generators: makeDestinationHelp(
    'generators',
    destinationTitle('generators'),
    'Inspect registered load generators and maintain generator tags, location labels, and metadata.',
    'Metadata updates apply inside this editor and assist targeted generator pool matching.',
    false,
    destinationDocsHref('generators'),
  ),
  github: makeDestinationHelp(
    'github',
    destinationTitle('github'),
    'Configure deployment-wide GitHub or GitHub Enterprise Server OAuth, App credentials, webhooks, and default repository templates.',
    'Secrets stay in controller environment variables or mounted key files. Save before testing user OAuth connection or App installations.',
    true,
    destinationDocsHref('github'),
  ),
  prometheus: makeDestinationHelp(
    'prometheus',
    destinationTitle('prometheus'),
    'Connect the controller’s platform-metrics Prometheus server used for APEX infrastructure graphs and datasource variable resolution.',
    'This connection serves platform telemetry graphs; per-project target system Prometheus sources live under Test Capture & Publishing.',
    true,
    destinationDocsHref('prometheus'),
  ),
  opensearch: makeDestinationHelp(
    'opensearch',
    destinationTitle('opensearch'),
    'Connect OpenSearch to extract production request-rate time series into synthetic traffic profiles.',
    'Use either username/password env var or bearer token env var (mutually exclusive); production authenticated URLs require HTTPS.',
    true,
    destinationDocsHref('opensearch'),
  ),
  grafana: makeDestinationHelp(
    'grafana',
    destinationTitle('grafana'),
    'Enable the backend Grafana proxy used to discover datasources and render imported dashboard panels.',
    'Requires both a server URL and a service-account token environment variable when enabled.',
    true,
    destinationDocsHref('grafana'),
  ),
  powerbi: makeDestinationHelp(
    'powerbi',
    destinationTitle('powerbi'),
    'Configure Azure AD app credentials and Power BI workspace settings for pushing completed test statistics into datasets.',
    'Save edits before running Test connection or recreating push datasets.',
    true,
    destinationDocsHref('powerbi'),
  ),
  'ai-agent': makeDestinationHelp(
    'ai-agent',
    destinationTitle('ai-agent'),
    'Configure the optional AI companion provider, model endpoint, sealed or environment API key, and token or timeout guardrails for Script editor Author and Debug.',
    'Disabled by default. Save endpoint settings before storing an API key or running Test connection; outbound context masks hosts and never includes literal URLs, bodies, headers, dataset rows, or secrets.',
    true,
    destinationDocsHref('ai-agent'),
  ),
  authentication: makeDestinationHelp(
    'authentication',
    destinationTitle('authentication'),
    'Select the controller identity mode (Dev Bypass, Local Test Login, Trusted Headers, or Native OIDC) and configure upstream claims or proxy gates.',
    'Switching access control modes requires restarting the controller. Under production posture, Trusted Headers must configure a CIDR allowlist or shared proxy secret env var.',
    true,
    destinationDocsHref('authentication'),
  ),
  features: makeDestinationHelp(
    'features',
    destinationTitle('features'),
    'Toggle script creation, importer paths, and workload presets permitted inside each tenancy domain.',
    'Policies are saved per domain inside this panel; disabling a parent feature automatically disables dependent child features.',
    false,
    destinationDocsHref('features'),
  ),
  imports: makeDestinationHelp(
    'imports',
    destinationTitle('imports'),
    'Govern whether administrators can opt in to migrating recoverable plaintext secrets from protected import sessions into project secret stores.',
    'Default off for strict zero-migration compliance. Even when allowed, imports remain create-only and never overwrite existing secrets.',
    true,
    destinationDocsHref('imports'),
  ),
  roles: makeDestinationHelp(
    'roles',
    destinationTitle('roles'),
    'Review built-in RBAC role capabilities, effective route permissions, and service-account key provisioning links.',
    'Read-only reference matrix backed by the controller RBAC policy; service-account API keys are created and rotated on Access.',
    false,
    destinationDocsHref('roles'),
  ),
  redaction: makeDestinationHelp(
    'redaction',
    destinationTitle('redaction'),
    'Author custom regex redaction rules that scrub sensitive values from project recordings and HAR artifacts after built-in scrubbing runs.',
    'Use Validate and preview before saving project governance changes to confirm regex matching without breaking test correlation.',
    true,
    destinationDocsHref('redaction'),
  ),
  audit: makeDestinationHelp(
    'audit',
    destinationTitle('audit'),
    'Filter, inspect, and export controller security and configuration audit events.',
    'Read-only ledger; use filters before exporting up to 1,000 matching events to CSV.',
    false,
    destinationDocsHref('audit'),
  ),
}

export function getDestinationHelp(destinationId: string): SettingsDestinationHelp {
  const exact = SETTINGS_DESTINATION_HELP[destinationId]
  if (exact) return exact
  const dest = settingsDestination(destinationId)
  return makeDestinationHelp(
    destinationId,
    dest?.title || destinationTitle(destinationId),
    'Inspect and manage configuration for this Settings view.',
    'Review scope and save behavior shown above before leaving the view.',
    true,
    destinationDocsHref(destinationId),
  )
}

const TELEMETRY_BUDGET_HELP_COPY: Record<TelemetryBudgetKey, { label: string; whatItDoes: string; implications: string }> = {
  max_telemetry_sample_age_ms: {
    label: 'Max telemetry sample age',
    whatItDoes: 'Sets the maximum end-to-end delay allowed between sample capture on load generators and dashboard publication by the controller.',
    implications: 'Breaching raises telemetry degradation warnings in live runs and Diagnostics; 0 disables this budget.',
  },
  max_telemetry_generator_lag_ms: {
    label: 'Max generator lag',
    whatItDoes: 'Caps how long load generators may take to capture, sketch, and serialize metric batches before sending to the controller.',
    implications: 'Persistent breaches indicate CPU starvation or excessive metrics cardinality on generator pods; 0 disables this budget.',
  },
  max_telemetry_transport_lag_ms: {
    label: 'Max transport lag',
    whatItDoes: 'Caps network delivery latency for metrics frames traveling from load generators to the controller.',
    implications: 'Breaches point to controller ingress congestion or cross-region generator links; 0 disables this budget.',
  },
  max_telemetry_controller_fanout_ms: {
    label: 'Max controller fan-out',
    whatItDoes: 'Caps controller receipt-to-WebSocket broadcast latency across connected dashboard clients.',
    implications: 'Breaches signal controller event-loop contention or slow WebSocket consumers; 0 disables this budget.',
  },
  max_telemetry_browser_render_lag_ms: {
    label: 'Max browser render lag',
    whatItDoes: 'Sets an advisory client receive-to-paint target recorded in each run’s telemetry policy distributions.',
    implications: 'Advisory only: exceeding this threshold records client render samples without degrading overall run validity; 0 disables this budget.',
  },
}

const FIELD_HELP_ENTRIES: readonly SettingsFieldHelp[] = [
  // --- Personal preferences ---
  {
    key: 'personal.theme',
    label: 'Dashboard Theme',
    destinationId: 'preferences',
    scopeLabel: 'This browser only',
    whatItDoes: 'Selects the color palette for this browser or tracks your operating system light/dark preference.',
    implications: 'Applies immediately and persists in local browser storage without altering anyone else’s view.',
    options: THEME_OPTIONS.map(opt => ({
      value: opt.value,
      label: opt.label,
      description: opt.value === 'system'
        ? 'Switches automatically between Light Theme and Dark Theme to match your OS color scheme.'
        : `Always render the dashboard using the ${opt.label} palette in this browser.`,
    })),
  },
  {
    key: 'personal.motion',
    label: 'Motion',
    destinationId: 'preferences',
    scopeLabel: 'This browser only',
    whatItDoes: 'Controls interface transitions and smooth scrolling animations in this browser.',
    implications: 'Select Reduce motion to disable non-essential transitions even if your operating system setting allows motion.',
    options: [
      { value: 'system', label: 'Follow device preference', description: 'Follows your operating system reduced-motion accessibility setting.' },
      { value: 'reduce', label: 'Reduce motion', description: 'Minimizes animations, transitions, and smooth scrolling across dialogs and charts.' },
    ],
  },
  {
    key: 'personal.table_rows',
    label: 'Default rows per table',
    destinationId: 'preferences',
    scopeLabel: 'This browser only',
    whatItDoes: 'Sets the default fixed-viewport height (roughly 10 or 25 visible rows) for scrollable dashboard tables.',
    implications: 'All table rows scroll smoothly inside the bounded viewport without page breaks; full-height catalog tables size to the available window height.',
    options: [
      { value: '10', label: '10 rows', description: 'Compact fixed viewport (~440 px, about 10 rows tall) that keeps page scroll minimal.' },
      { value: '25', label: '25 rows', description: 'Taller fixed viewport (~760 px, about 25 rows tall) to scan larger tables at once.' },
    ],
  },
  {
    key: 'personal.word_wrap',
    label: 'Editor word wrap',
    destinationId: 'preferences',
    scopeLabel: 'This browser only',
    whatItDoes: 'Determines whether long lines wrap at editor boundaries or scroll horizontally in script and JSON code editors.',
    implications: 'Affects visual display in this browser only and never injects line breaks into saved scripts.',
    options: [
      { value: 'on', label: 'Wrap long lines', description: 'Wraps long URLs, payloads, and DSL lines inside the visible editor width.' },
      { value: 'off', label: 'Scroll horizontally', description: 'Keeps each line on a single row with horizontal scrolling.' },
    ],
  },
  {
    key: 'personal.desktop_notifications',
    label: 'Desktop Notifications',
    destinationId: 'preferences',
    scopeLabel: 'This browser only',
    whatItDoes: 'Toggles native OS notifications in the APEX Load desktop shell when tests finish, fail, or encounter shakeout errors while backgrounded.',
    implications: 'Available only inside the desktop workspace; team webhook and email routes are separate.',
  },

  // --- Platform ---
  {
    key: 'general.api_endpoint',
    label: 'API Endpoint',
    destinationId: 'platform',
    scopeLabel: 'Entire deployment',
    bounds: 'Non-empty host:port or :port address',
    restartRequired: true,
    whatItDoes: 'Configures the bind address served by the controller REST API and WebSocket hub.',
    implications: 'Takes effect only after restarting the controller; an invalid bind address can prevent the controller from listening cleanly.',
  },
  {
    key: 'general.max_concurrent_tests',
    label: 'Max Concurrent Tests',
    destinationId: 'platform',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 1',
    whatItDoes: 'Caps how many load tests the controller may execute simultaneously across all projects.',
    implications: 'Tests started beyond this global limit remain queued or rejected based on admission rules.',
  },
  {
    key: 'general.metrics_interval_seconds',
    label: 'Metrics Interval (seconds)',
    destinationId: 'platform',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 1 second',
    whatItDoes: 'Controls how often the controller aggregates and publishes live metrics snapshots over WebSockets during runs.',
    implications: 'Smaller intervals increase UI responsiveness and controller/browser fan-out load; P99 consecutive-sample stop rules evaluate on local ticks.',
  },
  {
    key: 'general.usage_snapshot_interval_seconds',
    label: 'Usage Snapshot Cadence (seconds)',
    destinationId: 'platform',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 0 seconds (0 disables scheduled capture)',
    whatItDoes: 'Schedules automatic durable usage accounting snapshots for chargeback and governance tracking.',
    implications: 'Set to 0 to capture snapshots only manually from the Usage accounting view or API.',
  },
  {
    key: 'client_app.availability',
    label: 'Desktop Client Promotion',
    destinationId: 'platform',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Controls whether hosted browser sessions display prompts and links promoting the optional APEX Load desktop app.',
    implications: 'Hiding promotion only removes UI calls-to-action; API authentication and RBAC remain unchanged.',
    options: [
      { value: 'disabled', label: 'Disabled', description: 'Omits desktop app promotional banners and links in browser sessions.' },
      { value: 'enabled', label: 'Enabled', description: 'Promotes opening workspaces and recordings in the APEX Load desktop shell.' },
    ],
  },
  {
    key: 'client_downloads.enabled',
    label: 'Client Software Downloads',
    destinationId: 'platform',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Enables or disables the dashboard “Download client” menu and its underlying installer download endpoints for Recording Agent and the desktop app.',
    implications: 'When disabled, operators cannot pull Recording Agent or desktop installers directly from this controller.',
  },
  {
    key: 'archive_retention.enabled',
    label: 'Retention Enabled',
    destinationId: 'retention',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Enables archive expiration planning and pruning using the retention windows below when Plan Retention or Apply Retention is run.',
    implications: 'Expired run archives and HAR files stay until Apply Retention is run. This switch does not cover device files: device videos, screenshots and device logs are deleted after Device evidence retention days even when it is off. Pending edits to retention must be saved before executing Plan Retention or Apply Retention.',
  },
  {
    key: 'archive_retention.default_retention_days',
    label: 'Default Retention Days',
    destinationId: 'retention',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 1 day',
    whatItDoes: 'Sets the number of days run archives are retained before becoming eligible for pruning.',
    implications: 'Lowering this value marks older completed archives as prune candidates the next time Plan Retention or Apply Retention is run; no run archive is pruned on a schedule. Device files have their own window, Device evidence retention days, and are deleted without Apply Retention.',
  },
  {
    key: 'archive_retention.har_retention_days',
    label: 'HAR Retention Days',
    destinationId: 'retention',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 1 day',
    whatItDoes: 'Sets a dedicated retention window for captured browser HAR artifacts, which often include full HTTP bodies.',
    implications: 'Shorter HAR windows reduce storage footprint and limit exposure of retained network captures once Apply Retention is run; expired HAR artifacts are not pruned on a schedule.',
  },
  {
    key: 'archive_retention.device_evidence_retention_days',
    label: 'Device evidence retention days',
    destinationId: 'retention',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 1 day (7 by default), or -1 to keep the files',
    whatItDoes: 'Sets how many days after a run its device videos, screenshots and device logs are kept. -1 keeps them as long as the run archive.',
    implications: 'They can show personal data on the device, so after this window APEX deletes the files from the run archive, on disk or in object storage, at its next hourly check, even when Retention Enabled is off. The first check comes about an hour after an upgraded controller first starts; a later start waits only for the rest of that hour, and at least 5 minutes. Exempt is only a run whose retention policy has a compliance class other than standard and keeps it longer: its files stay until that policy ends. Pinned baselines and runs in saved comparisons are not exempt, but a saved comparison still works afterwards. Each deletion is in the audit log. The rest of the run stays, and its integrity check records when the files were deleted. A shorter value deletes older files at the next check; they cannot be brought back. Copies that are not the archive, such as bucket object versions, backups or downloads, are not touched. APEXLOAD_ARCHIVE_DEVICE_EVIDENCE_RETENTION_DAYS on the controller overrides this value; off keeps the files.',
  },
  {
    key: 'archive_retention.har_artifact_dir',
    label: 'HAR Artifact Directory',
    destinationId: 'retention',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Overrides the filesystem path swept by archive retention when locating browser HAR artifacts.',
    implications: 'Leave blank to use the controller’s default storage directory.',
  },

  // --- Alerts & Scheduling ---
  {
    key: 'thresholds.max_error_rate_pct',
    label: 'Max Error Rate (%)',
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment',
    bounds: '0 to 100% (optional)',
    whatItDoes: 'Triggers a live threshold alert, dispatches notification webhooks, and auto-stops runs whose transaction error percentage exceeds this ceiling.',
    implications: 'Leave blank to disable automatic deployment-wide error-rate aborts.',
  },
  {
    key: 'thresholds.max_p99_latency_ms',
    label: 'Max Response Time (P99 ms)',
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment',
    bounds: '> 0 ms (optional)',
    whatItDoes: 'Sets the deployment P99 response-time budget evaluated against live run metrics.',
    implications: 'Breaching raises alerts and webhooks; runs auto-stop only when P99 Stop After Breached Samples is also positive.',
  },
  {
    key: 'thresholds.p99_latency_stop_consecutive_samples',
    label: 'P99 Stop After Breached Samples',
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 0 (requires Max Response Time P99 when > 0)',
    whatItDoes: 'Configures how many consecutive live metric intervals above Max Response Time (P99 ms) trigger an automatic test stop.',
    implications: 'Requires Max Response Time (P99 ms) to be set when greater than 0; 0 or blank keeps P99 alert-only.',
  },
  {
    key: 'thresholds.phase_latency',
    label: 'Phase latency rules',
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment',
    bounds: 'Up to 20 unique phase + percentile rules (> 0 ms)',
    whatItDoes: 'Monitors individual HTTP phase percentiles (DNS, Connect, TLS, Server, Download) across live samples with optional consecutive-breach auto-stop.',
    implications: 'Each phase and percentile combination may appear at most once. Older generators omitting phase timings reset breach counts without false alarms.',
  },
  {
    key: 'metric_slas.defaults',
    label: 'Metric SLA defaults',
    destinationId: 'metric-slas',
    scopeLabel: 'Entire deployment',
    bounds: 'Up to 64 defaults; a saved default keeps its metric and unit',
    whatItDoes: 'Pass/fail limits on route latency and monitored metrics that apply to every run reporting the metric. Judged once when the run ends.',
    implications: 'A fail-severity default fails a run that breaches it and makes a run Inconclusive when the metric is reported but cannot be judged. Scenarios can override the limit or turn a default off.',
  },
  {
    key: 'thresholds.max_avg_server_processing_ms',
    label: 'Max Avg Server Processing (ms)',
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment',
    bounds: '> 0 ms (optional)',
    whatItDoes: 'Raises a live alert when the slowest transaction’s average server processing time exceeds this threshold.',
    implications: 'Alert-only indicator; does not abort running tests.',
  },
  {
    key: 'thresholds.max_avg_transfer_ms',
    label: 'Max Avg Transfer Time (ms)',
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment',
    bounds: '> 0 ms (optional)',
    whatItDoes: 'Raises a live alert when the slowest transaction’s average payload download/transfer time exceeds this threshold.',
    implications: 'Alert-only indicator helpful for catching bandwidth bottlenecks; does not stop runs.',
  },
  {
    key: 'thresholds.fleet_constrained_available_slots',
    label: 'Fleet Constrained Free Slots',
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 0 free VUser slots',
    whatItDoes: 'Triggers warning-severity routed fleet alerts when a load generator drops to or below this many free VUser slots.',
    implications: 'Affects routed fleet alerts and webhooks; must stay strictly higher than Fleet Saturated Free Slots when both are set.',
  },
  {
    key: 'thresholds.fleet_saturated_available_slots',
    label: 'Fleet Saturated Free Slots',
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 0 (< Constrained Free Slots)',
    whatItDoes: 'Triggers critical/danger fleet alerts when a generator’s remaining free VUser slots fall to or below this floor.',
    implications: 'Evaluated before the constrained threshold, so it must remain lower than Fleet Constrained Free Slots.',
  },
  ...(Object.keys(TELEMETRY_BUDGET_HELP_COPY) as TelemetryBudgetKey[]).map(key => ({
    key: `thresholds.${key}`,
    label: TELEMETRY_BUDGET_HELP_COPY[key].label,
    destinationId: 'thresholds',
    scopeLabel: 'Entire deployment' as const,
    bounds: `Integer >= 0 ms (0 disables; default ${TELEMETRY_BUDGET_DEFAULTS[key]} ms)`,
    whatItDoes: TELEMETRY_BUDGET_HELP_COPY[key].whatItDoes,
    implications: TELEMETRY_BUDGET_HELP_COPY[key].implications,
  })),
  {
    key: 'notifications.webhooks.name',
    label: 'Webhook Name',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Assigns a recognizable operator label to this notification webhook route.',
    implications: 'Displayed in alert diagnostics and route cards; leave blank to label by index.',
  },
  {
    key: 'notifications.webhooks.format',
    label: 'Format',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Determines the payload schema and authentication contract used when delivering webhook events.',
    implications: 'Grafana and Dynatrace formats require an API/service-account token; changing format clears an un-rotated saved token marker.',
    options: [
      { value: 'slack', label: 'Slack Block Kit', description: 'Delivers rich Block Kit webhook messages to Slack incoming webhooks.' },
      { value: 'teams', label: 'Microsoft Teams Adaptive Card', description: 'Formats run and alert notifications as Microsoft Teams Adaptive Cards.' },
      { value: 'dynatrace', label: 'Dynatrace Events API v2', description: 'Pushes ingest events to Dynatrace using an entity selector and API token.' },
      { value: 'grafana', label: 'Grafana annotations', description: 'Creates tagged annotations on Grafana dashboards during run lifecycle events.' },
      { value: 'cloudevents', label: 'CloudEvents 1.0', description: 'Emits structured CloudEvents 1.0 envelopes for orchestrators and AI agents.' },
    ],
  },
  {
    key: 'notifications.webhooks.url',
    label: 'Destination URL',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    bounds: 'Absolute http:// or https:// URL',
    whatItDoes: 'Specifies the webhook endpoint invoked by the controller when subscribed events occur.',
    implications: 'Changing the URL invalidates the existing saved token marker on authenticated targets until re-entered.',
  },
  {
    key: 'notifications.webhooks.api_token',
    label: 'API / Service-Account Token',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    sensitive: true,
    whatItDoes: 'Stores the write-only bearer credential required for Grafana annotation or Dynatrace Events API v2 routes.',
    implications: 'Tokens are write-only and never readable back from the UI after saving; leave blank when keeping an existing saved token.',
  },
  {
    key: 'notifications.webhooks.timeout_minutes',
    label: 'Event Timeout (minutes)',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    bounds: '0 to 360 minutes (Dynatrace)',
    whatItDoes: 'Controls how long Dynatrace keeps injected performance-test annotation events open before auto-closing.',
    implications: 'Applies to Dynatrace Events API v2 routes; keep above expected test duration or 0 for instant events.',
  },
  {
    key: 'notifications.webhooks.entity_selector',
    label: 'Entity Selector',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Targets specific Dynatrace monitored entities (hosts, services, applications) attached to test lifecycle events.',
    implications: 'Uses Dynatrace Entity Selector syntax such as type(SERVICE),entityName.equals(CheckoutService).',
  },
  {
    key: 'notifications.webhooks.events',
    label: 'Webhook Event Filters',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Selects whether this route receives every test, telemetry, RCA, and fleet event or a curated subset.',
    implications: 'Choosing Selected events requires keeping at least one event checked.',
  },
  {
    key: 'notifications.webhooks',
    label: 'Notification routes',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Lists configured Slack, Microsoft Teams, Dynatrace, Grafana, and CloudEvents webhook routes for test and telemetry notifications.',
    implications: 'Adding or removing routes here stages pending deployment edits until saved.',
  },
  {
    key: 'notifications.webhooks.enabled',
    label: 'Enabled',
    destinationId: 'notifications',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Pauses or activates event delivery for this webhook route without deleting its URL or token.',
    implications: 'Diagnostics sending tests against saved routes require the route to be enabled and saved.',
  },
  {
    key: 'schedule_defaults.approval_policy',
    label: 'Approval Policy',
    destinationId: 'scheduling',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Sets the default execution approval posture seeded into newly created recurring test schedules.',
    implications: 'Existing schedules retain their individual policies; manual/restricted policies pause scheduled execution until approved.',
    options: [
      { value: 'auto', label: 'Auto approve', description: 'Automatically authorizes recurring runs without operator sign-off.' },
      { value: 'manual_review', label: 'Manual review', description: 'Requires an operator to approve each scheduled run before execution.' },
      { value: 'high_cost', label: 'High cost', description: 'Flags large or resource-intensive schedules for cost review.' },
      { value: 'off_hours', label: 'Off hours', description: 'Tags schedules intended for off-peak maintenance windows.' },
      { value: 'production', label: 'Production', description: 'Enforces production schedule review semantics.' },
      { value: 'quota_burst', label: 'Quota burst', description: 'Evaluates runs that temporarily exceed baseline quota allocations.' },
    ],
  },
  {
    key: 'schedule_defaults.missed_run_policy',
    label: 'Missed Run Policy',
    destinationId: 'scheduling',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Defines how newly created recurring schedules recover after controller downtime misses one or more cron windows.',
    implications: 'Choose Skip missed runs to avoid surprise load spikes when a controller restarts.',
    options: [
      { value: 'skip', label: 'Skip missed runs', description: 'Ignores missed windows and waits for the next future cron occurrence.' },
      { value: 'catch_up_once', label: 'Catch up once', description: 'Runs one backfill execution immediately on recovery, regardless of how many windows elapsed.' },
      { value: 'catch_up_all', label: 'Catch up all', description: 'Queues every missed occurrence sequentially on recovery.' },
      { value: 'require_operator_decision', label: 'Require operator decision', description: 'Holds missed runs until an operator chooses to execute or skip them.' },
    ],
  },
  {
    key: 'schedule_defaults.blackout_window',
    label: 'Blackout Window',
    destinationId: 'scheduling',
    scopeLabel: 'Entire deployment',
    bounds: 'Both start and end in HH:MM 24h format (or both blank)',
    whatItDoes: 'Defines a default daily no-run time range evaluated in each schedule’s configured timezone.',
    implications: 'Both start and end times must be filled together using HH:MM format, or both cleared.',
  },
  {
    key: 'schedule_defaults.availability_window',
    label: 'Availability Window',
    destinationId: 'scheduling',
    scopeLabel: 'Entire deployment',
    bounds: 'Both start and end in HH:MM 24h format (or both blank)',
    whatItDoes: 'Restricts new schedules by default to a daily weekday operating window.',
    implications: 'Leave both fields blank to allow scheduled runs on any day and hour outside blackout windows.',
  },

  // --- Infrastructure ---
  {
    key: 'capacity_planning.availability.source',
    label: 'Availability Source',
    destinationId: 'capacity',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Selects whether pre-flight capacity calculations trust only Configured Available Generators or take the minimum with live connected generators.',
    implications: 'Using Configured plus live prevents scheduling runs above current live fleet capacity when generators disconnect.',
    options: [
      { value: 'configured', label: 'Configured generators only', description: 'Plans strictly against the static Configured Available Generators ceiling.' },
      { value: 'configured_plus_live', label: 'Configured plus live availability', description: 'Caps available capacity at min(configured, live connected generators).' },
    ],
  },
  {
    key: 'capacity_planning.availability.configured_available_generators',
    label: 'Configured Available Generators',
    destinationId: 'capacity',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 1 generator',
    whatItDoes: 'Sets the deployment baseline generator count available across global planning and standing allocations.',
    implications: 'Always-active global reservations cannot exceed this count; lowering it below reserved totals blocks save.',
  },
  {
    key: 'capacity_planning.headroom_pct',
    label: 'Headroom (%)',
    destinationId: 'planning',
    scopeLabel: 'Entire deployment',
    bounds: '0 to < 100%',
    whatItDoes: 'Reserves spare per-generator capacity safety margin during pod sizing calculations.',
    implications: 'Higher headroom spreads tests across more generators; 0 uses 100% of each generator profile’s VUser ceiling.',
  },
  {
    key: 'capacity_planning.pod_reservations_enabled',
    label: 'Enforce peak pod reservations',
    destinationId: 'planning',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Enforces pre-reserved peak load-generator pod capacity when admitting high-VUser workloads.',
    implications: 'Prevents overcommitting shared generator capacity when concurrent peaks overlap.',
  },
  {
    key: 'capacity_planning.generator.cpu_cores',
    label: 'Generator CPU (cores)',
    destinationId: 'planning',
    scopeLabel: 'Entire deployment',
    bounds: '> 0 CPU cores',
    whatItDoes: 'Documents the baseline CPU cores per standard load generator pod or host for sizing math.',
    implications: 'Use presets or Live Pod Capacity to align planning estimates with real cluster limits.',
  },
  {
    key: 'capacity_planning.generator.memory_mb',
    label: 'Generator Memory (MB)',
    destinationId: 'planning',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 1 MB',
    whatItDoes: 'Documents the baseline RAM in MB per standard load generator pod or host for capacity sizing.',
    implications: 'Browser/heavy-protocol scenarios rely on accurate memory assumptions when projecting pod counts.',
  },
  {
    key: 'capacity_planning.generator.network_mbps',
    label: 'Generator Network (Mbps)',
    destinationId: 'planning',
    scopeLabel: 'Entire deployment',
    bounds: '> 0 Mbps',
    whatItDoes: 'Documents estimated per-generator network throughput budget used in sizing advice.',
    implications: 'Remains manually managed even when estimating CPU/memory from Live Pod Capacity.',
  },
  {
    key: 'capacity_planning.generator.max_vusers',
    label: 'Generator Max VUsers',
    destinationId: 'planning',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 1 VUser',
    whatItDoes: 'Sets the planning ceiling for VUsers assigned per generator before applying headroom.',
    implications: 'Used for planning and admission math only; hard per-pod safety remains controlled by APEXLOAD_GENERATOR_MAX_VUSERS.',
  },
  {
    key: 'capacity_planning.reservations',
    label: 'Standing allocations',
    destinationId: 'allocations',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Manages project-level generator reservations against the global capacity envelope or a named fleet pool.',
    implications: 'Adding or removing standing allocation rows adjusts planned capacity headroom once saved.',
  },
  {
    key: 'capacity_planning.reservations.project_id',
    label: 'Reservation project',
    destinationId: 'allocations',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Assigns a standing generator allocation exclusively to the selected project.',
    implications: 'Every allocation row requires a valid project before saving.',
  },
  {
    key: 'capacity_planning.reservations.pool_id',
    label: 'Reservation pool',
    destinationId: 'allocations',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Scopes the reservation either to a named fleet pool or to the global generator envelope.',
    implications: 'Always-active global reservations count against Configured Available Generators; pool-scoped reservations draw from that pool.',
  },
  {
    key: 'capacity_planning.reservations.reserved_generators',
    label: 'Reserved generators',
    destinationId: 'allocations',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer >= 0',
    whatItDoes: 'Specifies how many generators this standing allocation guarantees for its project.',
    implications: 'Global always-active reservations must sum to at most Configured Available Generators.',
  },
  {
    key: 'capacity_planning.reservations.window',
    label: 'Reservation window',
    destinationId: 'allocations',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Optionally bounds a standing reservation between start and end timestamps.',
    implications: 'Leave blank for a continuous allocation; time-windowed rows can overlap distinct maintenance periods.',
  },

  // --- Connections ---
  {
    key: 'github.enabled',
    label: 'Enable GitHub integration',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Enables global GitHub / GitHub Enterprise Server authentication and repository sync workflows.',
    implications: 'Individual projects still control repository allowlists and PR requirements via Project GitHub policy.',
  },
  {
    key: 'github.client_id',
    label: 'OAuth client ID',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Identifies the OAuth application registered on github.com or your GitHub Enterprise Server.',
    implications: 'Used with Client Secret Env Var when operators click Connect GitHub.',
  },
  {
    key: 'github.client_secret_env_var',
    label: 'Client Secret Env Var',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable supplying the GitHub OAuth client secret.',
    implications: 'Only the variable name is saved; the secret value stays out of database storage.',
  },
  {
    key: 'github.app_id',
    label: 'GitHub App ID',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Identifies the GitHub App installation used for non-interactive automation, webhook sync, and status checks.',
    implications: 'Requires an App Private Key Env Var or PEM key file on the controller.',
  },
  {
    key: 'github.app_slug',
    label: 'GitHub App Slug',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Stores the URL-friendly GitHub App slug shown when linking installation workflows.',
    implications: 'Matches the slug shown on your GitHub App settings page.',
  },
  {
    key: 'github.app_private_key_env_var',
    label: 'App Private Key Env Var',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable holding the GitHub App PEM private key.',
    implications: 'Used to mint short-lived installation access tokens when signing as the GitHub App.',
  },
  {
    key: 'github.app_private_key_file',
    label: 'App Private Key File',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Specifies a mounted filesystem path on the controller containing the GitHub App PEM private key.',
    implications: 'Alternative to setting the PEM content in an environment variable in Kubernetes deployments.',
  },
  {
    key: 'github.webhook_secret_env_var',
    label: 'Webhook Secret Env Var',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable used to verify HMAC signatures on incoming GitHub webhooks.',
    implications: 'Required to authenticate push and PR events for automatic repository synchronization.',
  },
  {
    key: 'github.pat_env_var',
    label: 'PAT Fallback Env Var',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names an optional controller environment variable supplying a Personal Access Token fallback.',
    implications: 'Used only when configured by Automation Mode and no App/OAuth token applies.',
  },
  {
    key: 'github.automation_mode',
    label: 'Automation Mode',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Controls the credential precedence used for automated GitHub sync and check-run publishing.',
    options: [
      { value: 'app_oauth_pat', label: 'App, OAuth, PAT', description: 'Tries GitHub App installation tokens first, then OAuth, then PAT fallback.' },
      { value: 'app', label: 'GitHub App only', description: 'Permits automated sync exclusively through installed GitHub Apps.' },
      { value: 'oauth', label: 'OAuth only', description: 'Requires user OAuth tokens and disables App/PAT fallback.' },
      { value: 'pat', label: 'PAT only', description: 'Uses only the configured PAT fallback environment variable.' },
    ],
  },
  {
    key: 'github.checks_enabled',
    label: 'Publish GitHub Checks',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Allows publishing APEX Load test outcome check runs onto commits and pull requests via the GitHub App.',
    implications: 'Requires GitHub App credentials and checks enabled at the project policy level.',
  },
  {
    key: 'github.api_base_url',
    label: 'API base URL',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Targets the GitHub REST API base URL (github.com or your GitHub Enterprise Server /api/v3 endpoint).',
    implications: 'Automatically allowed through the controller outbound egress guard once configured.',
  },
  {
    key: 'github.web_base_url',
    label: 'Web Base URL',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Targets the GitHub web UI origin used for OAuth browser redirects and deep repository links.',
    implications: 'Should match your GitHub Enterprise Server web hostname when using self-hosted GitHub.',
  },
  {
    key: 'github.scopes',
    label: 'Scopes',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Lists the OAuth scopes requested when operators connect their GitHub accounts.',
    implications: 'Default repo scope enables reading private scripts and opening sync pull requests.',
  },
  {
    key: 'github.default_repo',
    label: 'Default Repository',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Sets the deployment default owner/name repository inherited by projects without their own override.',
  },
  {
    key: 'github.default_branch',
    label: 'Default Branch',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Sets the deployment default target branch inherited across projects.',
  },
  {
    key: 'github.path_template',
    label: 'Path Template',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Defines where synced script JSON artifacts are stored inside repositories using {project} and {ref_key} tokens.',
  },
  {
    key: 'github.ca_cert_file',
    label: 'Internal CA Cert File',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Specifies a controller PEM CA bundle path for trusting internal GitHub Enterprise Server TLS certificates.',
  },
  {
    key: 'github.tls_insecure_skip_verify',
    label: 'Skip TLS verification (lab only)',
    destinationId: 'github',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Disables TLS certificate verification for local lab GitHub Enterprise Server instances.',
    implications: 'Never enable in production; prefer supplying an Internal CA Cert File instead.',
  },
  {
    key: 'prometheus.enabled',
    label: 'Enable APEX platform graphs',
    destinationId: 'prometheus',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Enables controller-side PromQL queries for APEX infrastructure and fleet platform graphs.',
    implications: 'Requires a valid Server URL when enabled.',
  },
  {
    key: 'prometheus.base_url',
    label: 'Server URL',
    destinationId: 'prometheus',
    scopeLabel: 'Entire deployment',
    bounds: 'Absolute http:// or https:// URL',
    whatItDoes: 'Points the controller to the Prometheus HTTP API backing APEX platform graphs.',
    implications: 'Queried directly from the controller backend using any configured bearer token.',
  },
  {
    key: 'prometheus.timeout_seconds',
    label: 'Timeout (seconds)',
    destinationId: 'prometheus',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer 1 to 60 seconds (default 5 s)',
    whatItDoes: 'Bounds maximum wait time per backend Prometheus query.',
  },
  {
    key: 'prometheus.bearer_token_env_var',
    label: 'Bearer token environment variable',
    destinationId: 'prometheus',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable supplying an optional Prometheus bearer token.',
  },
  {
    key: 'prometheus.allow_label_values',
    label: 'Resolve label_values() options',
    destinationId: 'prometheus',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Permits bounded queries during Grafana dashboard import to resolve template variable dropdown choices.',
  },
  {
    key: 'opensearch.enabled',
    label: 'Enable OpenSearch',
    destinationId: 'opensearch',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Enables OpenSearch traffic-profile discovery for production workload modeling.',
  },
  {
    key: 'opensearch.base_url',
    label: 'OpenSearch server URL',
    destinationId: 'opensearch',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Specifies the OpenSearch HTTP/HTTPS base endpoint queried by the controller.',
    implications: 'HTTPS is required for authenticated production connections.',
  },
  {
    key: 'opensearch.username',
    label: 'Username',
    destinationId: 'opensearch',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Sets the basic-authentication username paired with Password environment variable.',
  },
  {
    key: 'opensearch.password_env_var',
    label: 'Password environment variable',
    destinationId: 'opensearch',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable holding the OpenSearch password.',
    implications: 'Only the variable name is persisted; never enter a raw password here.',
  },
  {
    key: 'opensearch.bearer_token_env_var',
    label: 'Bearer token environment variable',
    destinationId: 'opensearch',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable holding an OpenSearch bearer token.',
    implications: 'Mutually exclusive with basic username/password authentication.',
  },
  {
    key: 'opensearch.timeout_seconds',
    label: 'OpenSearch timeout (seconds)',
    destinationId: 'opensearch',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer 1 to 60 seconds (default 10 s)',
    whatItDoes: 'Sets the per-request query timeout against the configured OpenSearch cluster.',
  },
  {
    key: 'grafana.enabled',
    label: 'Enable Grafana proxy',
    destinationId: 'grafana',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Turns on the backend Grafana datasource proxy for importing and querying Grafana panels.',
    implications: 'Requires both Grafana server URL and Service-account token environment variable when enabled.',
  },
  {
    key: 'grafana.base_url',
    label: 'Grafana server URL',
    destinationId: 'grafana',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Sets the base URL of your Grafana instance queried by the controller proxy.',
  },
  {
    key: 'grafana.service_account_token_env_var',
    label: 'Service-account token environment variable',
    destinationId: 'grafana',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable holding the Grafana service-account token.',
  },
  {
    key: 'grafana.timeout_seconds',
    label: 'Grafana timeout (seconds)',
    destinationId: 'grafana',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer 1 to 60 seconds (default 10 s)',
    whatItDoes: 'Bounds maximum wait time for proxied Grafana API requests.',
  },
  {
    key: 'powerbi.enabled',
    label: 'Enable Power BI publishing',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Displays the Publish to Power BI action on completed test run reports.',
    implications: 'Requires tenant ID, client ID, client secret env var, and workspace GUID when enabled.',
  },
  {
    key: 'powerbi.tenant_id',
    label: 'Azure AD tenant ID',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Identifies the Microsoft Entra ID tenant owning the Power BI service principal.',
  },
  {
    key: 'powerbi.client_id',
    label: 'Client ID',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Specifies the Azure AD application (client) ID authorized to push rows into Power BI datasets.',
  },
  {
    key: 'powerbi.client_secret_env_var',
    label: 'Client secret environment variable',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable holding the Azure AD app client secret.',
  },
  {
    key: 'powerbi.workspace_id',
    label: 'Workspace ID',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    bounds: 'UUID / GUID format',
    whatItDoes: 'Targets the Power BI workspace (group) receiving created or updated performance datasets.',
  },
  {
    key: 'powerbi.dataset_name',
    label: 'Dataset name',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the Power BI push dataset created on first publish (defaults to APEX Load Performance Runs).',
  },
  {
    key: 'powerbi.auth_base_url',
    label: 'Authority URL',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Overrides the default Microsoft Entra login authority endpoint for sovereign clouds.',
  },
  {
    key: 'powerbi.api_base_url',
    label: 'API base URL',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Overrides the default Power BI REST API endpoint for sovereign or isolated clouds.',
  },
  {
    key: 'powerbi.dashboard_base_url',
    label: 'Dashboard base URL (optional)',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Sets the external APEX Load URL used when generating deep links inside pushed Power BI rows.',
  },
  {
    key: 'powerbi.timeout_seconds',
    label: 'Timeout (seconds)',
    destinationId: 'powerbi',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer 1 to 60 seconds (default 30 s)',
    whatItDoes: 'Sets the HTTP timeout per Power BI API request during connection checks and dataset pushes.',
  },
  {
    key: 'ai_agent.enabled',
    label: 'Enable AI agent',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Makes the Agent companion tab interactive across Script editor Author and Debug surfaces for authorized project editors.',
    implications: 'Disabled by default; requires a configured model endpoint and controller AI agent policy permission to run completions.',
  },
  {
    key: 'ai_agent.provider',
    label: 'Provider',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Selects the wire protocol used when calling the configured model endpoint.',
    options: [
      { value: 'openai_compatible', label: 'OpenAI-compatible REST API', description: 'Calls OpenAI-compatible /chat/completions endpoints.' },
      { value: 'anthropic', label: 'Anthropic Messages API', description: 'Calls Anthropic /messages endpoints with temperature capped at 1.0.' },
      { value: 'gemini', label: 'Google Gemini API', description: 'Calls Google Gemini :generateContent model endpoints.' },
    ],
  },
  {
    key: 'ai_agent.base_url',
    label: 'Base URL',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    bounds: 'HTTP or HTTPS root URL without credentials, query string, or fragment',
    whatItDoes: 'Sets the root API URL used before provider paths such as /chat/completions, /messages, or :generateContent.',
    implications: 'Cross-origin redirects and egress proxies are disabled on outbound model requests.',
  },
  {
    key: 'ai_agent.model',
    label: 'Model',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Identifies the model name forwarded in companion completion and connection-test requests.',
  },
  {
    key: 'ai_agent.api_key_env_var',
    label: 'API key environment variable',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    bounds: 'Optional controller env var starting with APEXLOAD_',
    whatItDoes: 'Names the controller environment variable supplying an API key when no stored API key is saved.',
    implications: 'A stored API key in this panel takes precedence over the named environment variable.',
  },
  {
    key: 'ai_agent.stored_api_key',
    label: 'Stored API key',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    sensitive: true,
    whatItDoes: 'Stores an envelope-encrypted API key for the AI agent endpoint without displaying the secret back in the browser.',
    implications: 'Encrypted storage binds to the saved provider and base URL, so save pending changes before storing a key; takes precedence over api_key_env_var.',
  },
  {
    key: 'ai_agent.ca_cert_file',
    label: 'CA certificate file',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Specifies an optional PEM certificate bundle path on the controller for private HTTPS model gateways.',
  },
  {
    key: 'ai_agent.timeout_seconds',
    label: 'Timeout (seconds)',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer 1 to 120 seconds (default 30 s)',
    whatItDoes: 'Sets the maximum wait per AI agent model API request before timing out.',
  },
  {
    key: 'ai_agent.max_tokens',
    label: 'Max tokens',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer 64 to 8,192 tokens (default 2,048)',
    whatItDoes: 'Sets the completion token budget per model response.',
    implications: 'Increase this ceiling if reasoning models truncate responses before emitting a full answer.',
  },
  {
    key: 'ai_agent.temperature',
    label: 'Temperature',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    bounds: '0 to 2 (0 to 1 for Anthropic); blank uses provider default',
    whatItDoes: 'Controls optional sampling randomness for AI agent responses.',
  },
  {
    key: 'ai_agent.system_prompt',
    label: 'Administrator system prompt',
    destinationId: 'ai-agent',
    scopeLabel: 'Entire deployment',
    bounds: 'Optional text up to 4,000 characters',
    whatItDoes: 'Appends organization-specific engineering standards or environment guidance after the built-in untrusted-context guardrails.',
  },
  {
    key: 'admin_support.enabled',
    label: 'Enable admin support channel',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Enables the Ask admin launcher, command palette action, and support request submission API once Microsoft Entra authentication, webhook URL, and Dashboard base URL are configured.',
    implications: 'Disabled by default; log and error strings are stored only inside APEX Load for system administrators and never included in Teams Adaptive Cards.',
  },
  {
    key: 'admin_support.dashboard_base_url',
    label: 'Dashboard base URL',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'Absolute http/https URL without credentials, query, or fragment (required when enabled)',
    whatItDoes: 'Sets the external APEX Load URL linked from Teams Adaptive Cards so administrators can open each request’s scrubbed diagnostic bundle.',
  },
  {
    key: 'admin_support.channel_label',
    label: 'Channel label',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'Optional text up to 120 characters',
    whatItDoes: 'Displays the destination Microsoft Teams channel name inside the Ask admin dialog.',
  },
  {
    key: 'admin_support.guidance',
    label: 'Operator guidance',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'Optional text up to 500 characters',
    whatItDoes: 'Displays custom submission instructions at the top of the Ask admin dialog.',
  },
  {
    key: 'admin_support.entra_auth_mode',
    label: 'Entra authentication mode',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Selects how the controller acquires Microsoft Entra OAuth2 bearer tokens before invoking the Teams Workflows HTTP trigger.',
    options: [
      { value: 'client_secret', label: 'Entra client secret', description: 'Exchanges a sealed or environment-supplied Microsoft Entra client secret via OAuth2 client_credentials.' },
      { value: 'workload_identity', label: 'AKS Workload Identity', description: 'Exchanges the pod’s federated token (AZURE_FEDERATED_TOKEN_FILE) via Microsoft Entra workload identity.' },
    ],
  },
  {
    key: 'admin_support.tenant_id',
    label: 'Tenant ID',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'GUID (required when enabled)',
    whatItDoes: 'Identifies the Microsoft Entra directory tenant owning the app registration and Teams workflow.',
  },
  {
    key: 'admin_support.client_id',
    label: 'Client ID',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'GUID (required when enabled)',
    whatItDoes: 'Identifies the Microsoft Entra application registration authorized to invoke the Power Automate trigger.',
  },
  {
    key: 'admin_support.auth_base_url',
    label: 'Authority base URL',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'Microsoft Entra login authority host (default https://login.microsoftonline.com)',
    whatItDoes: 'Sets the Microsoft Entra login authority used when minting Power Platform bearer tokens.',
  },
  {
    key: 'admin_support.scope',
    label: 'OAuth scope',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'Power Platform /.default scope (default https://service.flow.microsoft.com/.default)',
    whatItDoes: 'Sets the OAuth2 audience scope requested for Workflows for Microsoft Teams / Power Automate triggers.',
  },
  {
    key: 'admin_support.client_secret_env_var',
    label: 'Client secret environment variable',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'Optional APEXLOAD_* variable name',
    whatItDoes: 'Names a controller environment variable supplying the Microsoft Entra client secret when no stored secret is sealed.',
  },
  {
    key: 'admin_support.stored_client_secret',
    label: 'Stored client secret',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    sensitive: true,
    whatItDoes: 'Stores a write-only envelope-encrypted Microsoft Entra client secret bound to the saved Tenant ID, Client ID, and Authority base URL.',
  },
  {
    key: 'admin_support.webhook_url_env_var',
    label: 'Webhook URL environment variable',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'Optional APEXLOAD_* variable name',
    whatItDoes: 'Names a controller environment variable supplying the Microsoft Teams Workflows trigger URL when no stored URL is sealed.',
  },
  {
    key: 'admin_support.stored_webhook_url',
    label: 'Stored webhook URL',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    sensitive: true,
    whatItDoes: 'Stores a write-only envelope-encrypted Workflows for Microsoft Teams / Power Automate trigger URL (*.api.powerplatform.com or *.logic.azure.com).',
  },
  {
    key: 'admin_support.allow_agent_requests',
    label: 'Allow AI and MCP agent requests',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Controls whether service accounts and MCP tools may submit user-confirmed support requests to administrators.',
    implications: 'Off by default. Human browser requests launched from the AI companion panel remain permitted when the channel is enabled.',
  },
  {
    key: 'admin_support.retention_days',
    label: 'Resolved bundle retention (days)',
    destinationId: 'admin-support',
    scopeLabel: 'Entire deployment',
    bounds: 'Integer 1 to 365 days (default 30 days)',
    whatItDoes: 'Sets how long resolved support requests and their diagnostic bundles remain stored before automatic age pruning.',
  },

  // --- Access & Security ---
  {
    key: 'auth.mode',
    label: 'Access Control Mode',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    restartRequired: true,
    whatItDoes: 'Selects how the controller verifies dashboard and API caller identities.',
    implications: 'Changes take effect after restarting the controller. Production posture rejects dev/local modes and requires a trusted proxy gate for Trusted Headers.',
    options: [
      { value: 'dev', label: 'Dev Bypass', description: 'Open local development access without upstream identity headers or OIDC login.' },
      { value: 'local', label: 'Local Test Login', description: 'Non-production persona login backed by database test fixtures (rejected under production env).' },
      { value: 'oidc', label: 'Native OIDC', description: 'Authorization-code OIDC login with signed controller session cookies.' },
      { value: 'trusted_headers', label: 'Trusted Headers', description: 'Delegates authentication to an upstream authenticating gateway via vetted proxy headers.' },
    ],
  },
  {
    key: 'auth.trusted_headers.provider_name',
    label: 'Provider Label',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Sets the upstream gateway or identity provider display name shown on sign-in prompts.',
  },
  {
    key: 'auth.login_url',
    label: 'Login URL',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Provides the upstream login URL or absolute path surfaced when a trusted-headers request is unauthenticated.',
  },
  {
    key: 'auth.trusted_proxy_cidrs',
    label: 'Trusted Proxy CIDRs',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Restricts which proxy client IP addresses or CIDR ranges may supply trusted identity headers.',
    implications: 'Without either CIDRs or Trusted Proxy Secret Environment Variable, Trusted Headers refuses to boot in production. Once set, unmatched requests are rejected.',
  },
  {
    key: 'auth.trusted_proxy_secret_env_var',
    label: 'Trusted Proxy Secret Environment Variable',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the controller environment variable containing the shared gateway secret required alongside identity headers.',
  },
  {
    key: 'auth.trusted_headers.logout_url',
    label: 'Logout URL',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Provides the upstream sign-out URL or path navigated to after ending an authenticated session.',
  },
  {
    key: 'auth.user_header',
    label: 'User Header',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Identifies the required HTTP header carrying the caller’s unique subject identifier.',
    implications: 'Requests lacking this header receive HTTP 401 before reaching protected routes.',
  },
  {
    key: 'auth.name_header',
    label: 'Display name Header',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the optional HTTP header forwarding a human-readable display name from the upstream gateway.',
  },
  {
    key: 'auth.email_header',
    label: 'Email Header',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the optional HTTP header carrying the caller’s email address.',
  },
  {
    key: 'auth.roles_header',
    label: 'Global Roles Header',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the header forwarding instance-wide RBAC roles (such as viewer, editor, project_admin, system_admin).',
    implications: 'Either Global Roles Header or Project Roles Header must be non-empty in Trusted Headers mode.',
  },
  {
    key: 'auth.project_roles_header',
    label: 'Project Roles Header',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the header supplying project-scoped role bindings in project-id=role format.',
  },
  {
    key: 'auth.oidc.provider_name',
    label: 'Provider Label',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Labels the OIDC identity provider in dashboard sign-in screens.',
  },
  {
    key: 'auth.issuer_url',
    label: 'Issuer URL',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Sets the OIDC discovery issuer URL used to fetch JWKS signing keys and verify ID tokens.',
  },
  {
    key: 'auth.client_id',
    label: 'Client ID',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Identifies the registered OIDC client application at your identity provider.',
  },
  {
    key: 'auth.client_secret_env_var',
    label: 'Client Secret Env Var',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the environment variable holding the OIDC client secret used during token exchange.',
  },
  {
    key: 'auth.redirect_url',
    label: 'Redirect URL',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Defines the exact OIDC callback URL registered at your identity provider (typically /api/v1/auth/callback).',
  },
  {
    key: 'auth.scopes',
    label: 'Scopes',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Lists the OIDC scopes requested during interactive sign-in (at least one required).',
  },
  {
    key: 'auth.roles_claim',
    label: 'Roles Claim',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the token claim containing global APEX Load RBAC roles.',
  },
  {
    key: 'auth.project_roles_claim',
    label: 'Project Roles Claim',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the token claim containing per-project role assignments.',
  },
  {
    key: 'auth.session_secret_env_var',
    label: 'Session Secret Env Var',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Names the environment variable supplying the signing key for APEX Load OIDC session cookies.',
  },
  {
    key: 'auth.logout_url',
    label: 'Post-Logout Redirect URL',
    destinationId: 'authentication',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Specifies where browsers navigate after APEX Load clears its local OIDC session cookie.',
  },
  {
    key: 'script_imports.allow_source_secret_migration',
    label: 'Allow source secret migration',
    destinationId: 'imports',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Permits project and system administrators to opt in when importing scripts with recoverable credentials into new project secrets.',
    implications: 'Default off. When enabled, import dialogs expose an unchecked migration option that remains create-only and never overwrites existing secrets.',
  },

  // --- Workspaces & Governance ---
  {
    key: 'domain.name',
    label: 'Selected Domain',
    destinationId: 'domains',
    scopeLabel: 'Active domain',
    bounds: 'Required non-empty domain name',
    whatItDoes: 'Sets the display name of the selected tenancy domain.',
    implications: 'Saved independently from deployment settings via the Domain Save button or Pending domain edits banner.',
  },
  {
    key: 'domain.description',
    label: 'Domain description',
    destinationId: 'domains',
    scopeLabel: 'Active domain',
    whatItDoes: 'Captures administrative notes describing the team or business unit owning this domain.',
    implications: 'Tracked alongside the domain name in the domain draft.',
  },
  {
    key: 'project.name',
    label: 'Project name',
    destinationId: 'projects',
    scopeLabel: 'Active project',
    bounds: 'Required non-empty project name',
    whatItDoes: 'Renames the currently selected workspace project.',
    implications: 'Shares the project governance draft; save edits before switching projects.',
  },
  {
    key: 'project.max_concurrent_tests',
    label: 'Project Max Concurrent Tests',
    destinationId: 'limits',
    scopeLabel: 'Active project',
    bounds: 'Integer >= 0 (blank or 0 = unlimited)',
    whatItDoes: 'Caps concurrent running tests belonging to the selected project.',
    implications: 'Never overrides a lower deployment Max Concurrent Tests cap.',
  },
  {
    key: 'project.max_vusers',
    label: 'Project Max VUsers',
    destinationId: 'limits',
    scopeLabel: 'Active project',
    bounds: 'Integer >= 0 (blank or 0 = unlimited)',
    whatItDoes: 'Caps total simultaneous active VUsers across all running tests in this project.',
  },
  {
    key: 'project.max_vusers_per_test',
    label: 'Project Max VUsers Per Test',
    destinationId: 'limits',
    scopeLabel: 'Active project',
    bounds: 'Integer >= 0 (blank or 0 = unlimited)',
    whatItDoes: 'Rejects any single run inside this project that requests more than this many VUsers.',
  },
  {
    key: 'project.max_test_duration_minutes',
    label: 'Project Max Test Duration (minutes)',
    destinationId: 'limits',
    scopeLabel: 'Active project',
    bounds: 'Integer >= 0 minutes (blank or 0 = unlimited)',
    whatItDoes: 'Rejects test configurations whose scheduled duration exceeds this limit in minutes.',
  },
  {
    key: 'project.pool_quotas',
    label: 'Pool quotas',
    destinationId: 'limits',
    scopeLabel: 'Active project',
    whatItDoes: 'Bounds maximum concurrent tests and VUsers this project may allocate from specific fleet pools.',
    implications: 'Pool quota rows are saved together with project governance or from the quota card controls.',
  },
  {
    key: 'project.github.enabled',
    label: 'Enable policy',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Enforces controller-side GitHub repository, branch, path, and pull-request rules for this project.',
    implications: 'Applies in addition to the deployment-wide GitHub integration settings.',
  },
  {
    key: 'project.github.allowed_repos',
    label: 'Allowed Repositories',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Lists comma-separated owner/repo patterns permitted for push and import inside this project.',
  },
  {
    key: 'project.github.allowed_branches',
    label: 'Allowed Branches',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Restricts which Git branches or branch globs (such as main or release/*) scripts may sync with.',
  },
  {
    key: 'project.github.path_template',
    label: 'Path Template',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Overrides the deployment repository file path template for scripts pushed from this project.',
  },
  {
    key: 'project.github.default_repo',
    label: 'Default Repository',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Overrides the deployment default repository for scripts created in this project.',
  },
  {
    key: 'project.github.default_branch',
    label: 'Default Branch',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Overrides the deployment default target branch when pushing or importing for this project.',
  },
  {
    key: 'project.github.default_sync_directory',
    label: 'Default Sync Folder',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Sets the default repository folder scanned or written during project script sync actions.',
  },
  {
    key: 'project.github.automation_identity',
    label: 'Automation Identity',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Identifies the commit or automation actor recorded for project-initiated GitHub operations.',
  },
  {
    key: 'project.github.app_installation_id',
    label: 'App Installation ID',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    bounds: 'Positive integer (optional)',
    whatItDoes: 'Pins automated operations for this project to a specific GitHub App installation ID.',
  },
  {
    key: 'project.github.require_pull_request',
    label: 'Require PR',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Requires dashboard-initiated script pushes to open a pull request rather than updating protected branches directly.',
  },
  {
    key: 'project.github.allow_direct_commit',
    label: 'Allow direct commit',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Permits pushing script changes directly to allowed branches without creating a pull request.',
  },
  {
    key: 'project.github.allow_import',
    label: 'Allow import',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Permits importing scripts into this project from allowed GitHub repositories.',
  },
  {
    key: 'project.github.allow_push',
    label: 'Allow push',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Permits exporting and committing script updates from this project back to GitHub.',
  },
  {
    key: 'project.github.bulk_sync_enabled',
    label: 'Bulk sync',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Allows multi-script repository synchronization actions for this project.',
  },
  {
    key: 'project.github.auto_sync_enabled',
    label: 'Webhook auto-sync',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Automatically reconciles linked project scripts when matching GitHub webhook events arrive.',
  },
  {
    key: 'project.github.checks_enabled',
    label: 'Publish checks',
    destinationId: 'github-policy',
    scopeLabel: 'Active project',
    whatItDoes: 'Enables reporting run outcome checks to GitHub commits for this project when global checks are also enabled.',
  },
  {
    key: 'project.redaction_rules',
    label: 'Project redaction rules',
    destinationId: 'redaction',
    scopeLabel: 'Active project',
    whatItDoes: 'Adds project-specific regex patterns applied after built-in scrubbing on recordings and HAR exports.',
    implications: 'Rules with an empty replacement fall back to [REDACTED]. Preview against sample payloads before saving.',
  },
]

export const SETTINGS_FIELD_HELP: Readonly<Record<string, SettingsFieldHelp>> = Object.fromEntries(
  FIELD_HELP_ENTRIES.map(entry => [entry.key, entry]),
)

const FIELD_SLUG_TO_KEY = new Map<string, string>()
for (const key of Object.keys(SETTINGS_FIELD_HELP)) {
  FIELD_SLUG_TO_KEY.set(key.replace(/[^a-zA-Z0-9_-]/g, '-'), key)
}
FIELD_SLUG_TO_KEY.set('schedule_defaults-blackout', 'schedule_defaults.blackout_window')
FIELD_SLUG_TO_KEY.set('schedule_defaults-availability', 'schedule_defaults.availability_window')
FIELD_SLUG_TO_KEY.set('domains-selected_name', 'domain.name')

const STATIC_DOM_ID_TO_FIELD: Readonly<Record<string, string>> = {
  'personal-theme': 'personal.theme',
  'personal-motion': 'personal.motion',
  'personal-table-rows': 'personal.table_rows',
  'personal-word-wrap': 'personal.word_wrap',
  'settings-domain-edit-name': 'domain.name',
  'settings-project-edit-name': 'project.name',
}

function resolveSlugToFieldTarget(slug: string): SelectedSettingTarget | null {
  const direct = FIELD_SLUG_TO_KEY.get(slug)
  if (direct) return { key: direct }

  const webhookMatch = slug.match(/^notifications-webhooks-(\d+)-(.+)$/)
  if (webhookMatch) {
    const rowIndex = Number(webhookMatch[1])
    const key = `notifications.webhooks.${webhookMatch[2]}`
    if (SETTINGS_FIELD_HELP[key]) return { key, rowIndex }
  }

  const reservationMatch = slug.match(/^capacity_planning-reservations-(\d+)-(.+)$/)
  if (reservationMatch) {
    const rowIndex = Number(reservationMatch[1])
    const key = `capacity_planning.reservations.${reservationMatch[2]}`
    if (SETTINGS_FIELD_HELP[key]) return { key, rowIndex }
  }

  const metricSlaMatch = slug.match(/^metric_slas-defaults(?:-(\d+))?(?:-(.+))?$/)
  if (metricSlaMatch) {
    const rowIndex = metricSlaMatch[1] ? Number(metricSlaMatch[1]) : undefined
    return { key: 'metric_slas.defaults', rowIndex }
  }

  const phaseMatch = slug.match(/^thresholds-phase_latency(?:-(\d+))?(?:-(.+))?$/)
  if (phaseMatch) {
    const rowIndex = phaseMatch[1] ? Number(phaseMatch[1]) : undefined
    return { key: 'thresholds.phase_latency', rowIndex }
  }

  return null
}

/**
 * Resolves a DOM focus or click event inside `.settings-main` to a field help
 * target, ignoring standalone action buttons/links so clicking Save or Remove
 * does not hijack the contextual help panel.
 */
export function resolveSettingFieldFromEventTarget(
  target: EventTarget | null,
  fieldIdPrefix = '',
): SelectedSettingTarget | null {
  if (!(target instanceof Element)) return null

  const actionEl = target.closest('button, a[href], [role="tab"]')
  if (actionEl && !actionEl.hasAttribute('data-setting-field')) {
    return null
  }

  const annotated = target.closest<HTMLElement>('[data-setting-field]')
  if (annotated?.dataset.settingField && SETTINGS_FIELD_HELP[annotated.dataset.settingField]) {
    const rowAttr = annotated.dataset.settingRowIndex
    const rowIndex = rowAttr !== undefined && /^\d+$/.test(rowAttr) ? Number(rowAttr) : undefined
    return { key: annotated.dataset.settingField, rowIndex }
  }

  let controlId = ''
  const formControl = target.closest<HTMLElement>('input, select, textarea')
  if (formControl?.id) {
    controlId = formControl.id
  } else {
    const labelEl = target.closest<HTMLLabelElement>('label')
    if (labelEl?.htmlFor) {
      controlId = labelEl.htmlFor
    } else if (labelEl?.control?.id) {
      controlId = labelEl.control.id
    } else {
      const labelledGroup = target.closest<HTMLElement>('[role="group"][aria-labelledby]')
      const labelledBy = labelledGroup?.getAttribute('aria-labelledby')
      if (labelledBy) controlId = labelledBy
    }
  }

  if (!controlId) return null

  const staticField = STATIC_DOM_ID_TO_FIELD[controlId]
  if (staticField) return { key: staticField }

  if (fieldIdPrefix && controlId.startsWith(`${fieldIdPrefix}-`)) {
    const slug = controlId.slice(fieldIdPrefix.length + 1)
    return resolveSlugToFieldTarget(slug)
  }

  return null
}

export function formatCatalogBoolean(value: boolean | undefined): string {
  return value ? 'Enabled' : 'Disabled'
}

export function formatCatalogText(value: string | undefined, emptyLabel = 'Not set'): string {
  const trimmed = value?.trim() || ''
  return trimmed || emptyLabel
}

const SINGULAR_UNITS: Record<string, string> = {
  days: 'day',
  samples: 'sample',
  slots: 'slot',
  cores: 'core',
  VUsers: 'VUser',
}

export function formatCatalogNumber(value: number | undefined, unit = '', emptyLabel = 'Not configured'): string {
  if (value === undefined || !Number.isFinite(value)) return emptyLabel
  const formatted = value.toLocaleString()
  if (unit === '%') return `${formatted}%`
  const displayUnit = value === 1 && unit in SINGULAR_UNITS ? SINGULAR_UNITS[unit] : unit
  return displayUnit ? `${formatted} ${displayUnit}` : formatted
}

export function formatCatalogOptionLabel(key: string, value: string | undefined, emptyLabel = 'Not set'): string {
  if (!value || !value.trim()) return emptyLabel
  const trimmed = value.trim()
  const match = SETTINGS_FIELD_HELP[key]?.options?.find(option => option.value === trimmed)
  return match?.label || trimmed
}

export function formatDraftOrNumber(draft: string | undefined, value: number | undefined, unit = '', emptyLabel = 'Not configured'): string {
  if (draft !== undefined) {
    const trimmed = draft.trim()
    if (!trimmed) return 'Blank (invalid)'
    const parsed = Number(trimmed)
    if (Number.isFinite(parsed) && String(parsed) === trimmed) {
      return formatCatalogNumber(parsed, unit, emptyLabel)
    }
    if (unit === '%') return `${trimmed}%`
    return unit ? `${trimmed} ${unit}` : trimmed
  }
  return formatCatalogNumber(value, unit, emptyLabel)
}

export function formatWebhookTokenState(webhook: { api_token?: string; has_api_token?: boolean } | undefined): string {
  if (!webhook) return 'Not set'
  if (webhook.api_token?.trim()) return 'Pending token edit'
  if (webhook.has_api_token) return 'Token saved'
  return 'Not set'
}

const WEBHOOK_DEFAULTS: Record<string, { valueText: string; optionValue?: string }> = {
  'notifications.webhooks.name': { valueText: 'Not set' },
  'notifications.webhooks.format': { valueText: 'Slack Block Kit', optionValue: 'slack' },
  'notifications.webhooks.url': { valueText: 'Not set' },
  'notifications.webhooks.api_token': { valueText: 'Not set' },
  'notifications.webhooks.timeout_minutes': { valueText: 'Not configured' },
  'notifications.webhooks.entity_selector': { valueText: 'Not set' },
  'notifications.webhooks.events': { valueText: 'All events' },
  'notifications.webhooks.enabled': { valueText: 'Enabled' },
}

const RESERVATION_DEFAULTS: Record<string, { valueText: string }> = {
  'capacity_planning.reservations.project_id': { valueText: 'Not set' },
  'capacity_planning.reservations.pool_id': { valueText: 'Global envelope' },
  'capacity_planning.reservations.reserved_generators': { valueText: '1' },
  'capacity_planning.reservations.window': { valueText: 'Always active' },
}

function resolveFieldRawForSystem(
  key: string,
  settings: DashboardSystemSettings,
  drafts: Record<string, string>,
  rowIndex?: number,
): { valueText: string; optionValue?: string } {
  const draft = drafts[key]
  switch (key) {
    case 'general.api_endpoint':
      return { valueText: formatCatalogText(settings.general.api_endpoint) }
    case 'general.max_concurrent_tests':
      return { valueText: formatDraftOrNumber(draft, settings.general.max_concurrent_tests) }
    case 'general.metrics_interval_seconds':
      return { valueText: formatDraftOrNumber(draft, settings.general.metrics_interval_seconds, 's') }
    case 'general.usage_snapshot_interval_seconds': {
      const val = settings.general.usage_snapshot_interval_seconds ?? 0
      if ((draft !== undefined ? draft.trim() : String(val)) === '0') {
        return { valueText: '0 s (disabled)' }
      }
      return { valueText: formatDraftOrNumber(draft, val, 's') }
    }
    case 'client_app.availability': {
      const val = settings.client_app?.availability === 'enabled' ? 'enabled' : 'disabled'
      return { valueText: val === 'enabled' ? 'Enabled' : 'Disabled', optionValue: val }
    }
    case 'client_downloads.enabled':
      return { valueText: formatCatalogBoolean(settings.client_downloads?.enabled !== false) }
    case 'archive_retention.enabled':
      return { valueText: formatCatalogBoolean(settings.archive_retention.enabled) }
    case 'archive_retention.default_retention_days':
      return { valueText: formatDraftOrNumber(draft, settings.archive_retention.default_retention_days, 'days') }
    case 'archive_retention.har_retention_days':
      return { valueText: formatDraftOrNumber(draft, settings.archive_retention.har_retention_days ?? 7, 'days') }
    case 'archive_retention.device_evidence_retention_days':
      return { valueText: (draft ?? String(settings.archive_retention.device_evidence_retention_days ?? 7)).trim() === '-1' ? 'Kept with the archive' : formatDraftOrNumber(draft, settings.archive_retention.device_evidence_retention_days || 7, 'days') }
    case 'archive_retention.har_artifact_dir':
      return { valueText: formatCatalogText(settings.archive_retention.har_artifact_dir, 'Controller default') }
    case 'thresholds.max_error_rate_pct':
      return { valueText: formatCatalogNumber(settings.thresholds.max_error_rate_pct, '%') }
    case 'thresholds.max_p99_latency_ms':
      return { valueText: formatCatalogNumber(settings.thresholds.max_p99_latency_ms, 'ms') }
    case 'thresholds.p99_latency_stop_consecutive_samples':
      return { valueText: formatCatalogNumber(settings.thresholds.p99_latency_stop_consecutive_samples, 'samples', 'Alert only') }
    case 'thresholds.phase_latency': {
      const rules = settings.thresholds.phase_latency ?? []
      return { valueText: rules.length ? `${rules.length} rule${rules.length === 1 ? '' : 's'}` : 'None configured' }
    }
    case 'metric_slas.defaults':
      return { valueText: metricSlaDefaultsSummary(settings.metric_slas?.defaults) || 'None configured' }
    case 'thresholds.max_avg_server_processing_ms':
      return { valueText: formatCatalogNumber(settings.thresholds.max_avg_server_processing_ms, 'ms') }
    case 'thresholds.max_avg_transfer_ms':
      return { valueText: formatCatalogNumber(settings.thresholds.max_avg_transfer_ms, 'ms') }
    case 'thresholds.fleet_constrained_available_slots':
      return { valueText: formatCatalogNumber(settings.thresholds.fleet_constrained_available_slots, 'slots', 'Inventory default') }
    case 'thresholds.fleet_saturated_available_slots':
      return { valueText: formatCatalogNumber(settings.thresholds.fleet_saturated_available_slots, 'slots', 'Not configured') }
    case 'thresholds.max_telemetry_sample_age_ms':
    case 'thresholds.max_telemetry_generator_lag_ms':
    case 'thresholds.max_telemetry_transport_lag_ms':
    case 'thresholds.max_telemetry_controller_fanout_ms':
    case 'thresholds.max_telemetry_browser_render_lag_ms': {
      const prop = key.replace(/^thresholds\./, '') as TelemetryBudgetKey
      const val = settings.thresholds[prop]
      return { valueText: val === 0 ? '0 ms (disabled)' : formatCatalogNumber(val, 'ms', 'Required') }
    }
    case 'notifications.webhooks.name':
    case 'notifications.webhooks.format':
    case 'notifications.webhooks.url':
    case 'notifications.webhooks.api_token':
    case 'notifications.webhooks.timeout_minutes':
    case 'notifications.webhooks.entity_selector':
    case 'notifications.webhooks.events':
    case 'notifications.webhooks.enabled': {
      const idx = rowIndex ?? 0
      const hook = settings.notifications.webhooks[idx]
      if (!hook) return WEBHOOK_DEFAULTS[key] ?? { valueText: 'Not set' }
      if (key === 'notifications.webhooks.name') return { valueText: formatCatalogText(hook.name, `Webhook ${idx + 1}`) }
      if (key === 'notifications.webhooks.format') {
        return {
          valueText: formatCatalogOptionLabel('notifications.webhooks.format', hook.format),
          optionValue: hook.format,
        }
      }
      if (key === 'notifications.webhooks.url') return { valueText: formatCatalogText(hook.url) }
      if (key === 'notifications.webhooks.api_token') return { valueText: formatWebhookTokenState(hook) }
      if (key === 'notifications.webhooks.timeout_minutes') return { valueText: formatCatalogNumber(hook.timeout_minutes, 'min') }
      if (key === 'notifications.webhooks.entity_selector') return { valueText: formatCatalogText(hook.entity_selector) }
      if (key === 'notifications.webhooks.events') {
        return { valueText: hook.events?.length ? `${hook.events.length} selected` : 'All events' }
      }
      return { valueText: formatCatalogBoolean(hook.enabled) }
    }
    case 'schedule_defaults.approval_policy': {
      const val = settings.schedule_defaults.approval_policy || 'auto'
      return { valueText: formatSchedulePolicyLabel(val), optionValue: val }
    }
    case 'schedule_defaults.missed_run_policy': {
      const val = settings.schedule_defaults.missed_run_policy || 'skip'
      return { valueText: formatSchedulePolicyLabel(val), optionValue: val }
    }
    case 'schedule_defaults.blackout_window': {
      const start = settings.schedule_defaults.blackout_start_time?.trim()
      const end = settings.schedule_defaults.blackout_end_time?.trim()
      return { valueText: start || end ? `${start || '--:--'} – ${end || '--:--'}` : 'None' }
    }
    case 'schedule_defaults.availability_window': {
      const start = settings.schedule_defaults.availability_start_time?.trim()
      const end = settings.schedule_defaults.availability_end_time?.trim()
      return { valueText: start || end ? `${start || '--:--'} – ${end || '--:--'}` : 'All weekdays' }
    }
    case 'capacity_planning.availability.source': {
      const val = settings.capacity_planning.availability.source
      return {
        valueText: val === 'configured_plus_live' ? 'Configured plus live' : 'Configured only',
        optionValue: val,
      }
    }
    case 'capacity_planning.availability.configured_available_generators':
      return {
        valueText: formatDraftOrNumber(draft, settings.capacity_planning.availability.configured_available_generators),
      }
    case 'capacity_planning.headroom_pct':
      return { valueText: formatDraftOrNumber(draft, settings.capacity_planning.headroom_pct, '%') }
    case 'capacity_planning.pod_reservations_enabled':
      return { valueText: formatCatalogBoolean(Boolean(settings.capacity_planning.pod_reservations_enabled)) }
    case 'capacity_planning.generator.cpu_cores':
      return { valueText: formatDraftOrNumber(draft, settings.capacity_planning.generator.cpu_cores, 'cores') }
    case 'capacity_planning.generator.memory_mb':
      return { valueText: formatDraftOrNumber(draft, settings.capacity_planning.generator.memory_mb, 'MB') }
    case 'capacity_planning.generator.network_mbps':
      return { valueText: formatDraftOrNumber(draft, settings.capacity_planning.generator.network_mbps, 'Mbps') }
    case 'capacity_planning.generator.max_vusers':
      return { valueText: formatDraftOrNumber(draft, settings.capacity_planning.generator.max_vusers, 'VUsers') }
    case 'notifications.webhooks': {
      const count = settings.notifications.webhooks.length
      return { valueText: count ? `${count} route${count === 1 ? '' : 's'}` : 'None configured' }
    }
    case 'capacity_planning.reservations': {
      const count = settings.capacity_planning.reservations?.length ?? 0
      return { valueText: count ? `${count} allocation${count === 1 ? '' : 's'}` : 'None configured' }
    }
    case 'capacity_planning.reservations.project_id':
    case 'capacity_planning.reservations.pool_id':
    case 'capacity_planning.reservations.reserved_generators':
    case 'capacity_planning.reservations.window': {
      const rows = settings.capacity_planning.reservations ?? []
      const row = rowIndex !== undefined ? rows[rowIndex] : undefined
      if (!row) return RESERVATION_DEFAULTS[key] ?? { valueText: 'Not set' }
      if (key === 'capacity_planning.reservations.project_id') return { valueText: formatCatalogText(row.project_id) }
      if (key === 'capacity_planning.reservations.pool_id') return { valueText: formatCatalogText(row.pool_id, 'Global envelope') }
      if (key === 'capacity_planning.reservations.reserved_generators') {
        const rowDraft = drafts[`capacity_planning.reservations.${rowIndex}.reserved_generators`]
        return { valueText: formatDraftOrNumber(rowDraft, row.reserved_generators) }
      }
      return {
        valueText: row.starts_at || row.ends_at
          ? `${row.starts_at || 'Now'} – ${row.ends_at || 'Open'}`
          : 'Always active',
      }
    }
    case 'github.enabled':
      return { valueText: formatCatalogBoolean(settings.github.enabled) }
    case 'github.client_id':
      return { valueText: formatCatalogText(settings.github.client_id) }
    case 'github.client_secret_env_var':
      return { valueText: formatCatalogText(settings.github.client_secret_env_var) }
    case 'github.app_id':
      return { valueText: settings.github.app_id ? String(settings.github.app_id) : 'Not set' }
    case 'github.app_slug':
      return { valueText: formatCatalogText(settings.github.app_slug) }
    case 'github.app_private_key_env_var':
      return { valueText: formatCatalogText(settings.github.app_private_key_env_var) }
    case 'github.app_private_key_file':
      return { valueText: formatCatalogText(settings.github.app_private_key_file) }
    case 'github.webhook_secret_env_var':
      return { valueText: formatCatalogText(settings.github.webhook_secret_env_var) }
    case 'github.pat_env_var':
      return { valueText: formatCatalogText(settings.github.pat_env_var) }
    case 'github.automation_mode':
      return {
        valueText: formatCatalogOptionLabel('github.automation_mode', settings.github.automation_mode),
        optionValue: settings.github.automation_mode,
      }
    case 'github.checks_enabled':
      return { valueText: formatCatalogBoolean(settings.github.checks_enabled) }
    case 'github.api_base_url':
      return { valueText: formatCatalogText(settings.github.api_base_url) }
    case 'github.web_base_url':
      return { valueText: formatCatalogText(settings.github.web_base_url) }
    case 'github.scopes':
      return { valueText: settings.github.scopes.length ? settings.github.scopes.join(', ') : 'None' }
    case 'github.default_repo':
      return { valueText: formatCatalogText(settings.github.default_repo) }
    case 'github.default_branch':
      return { valueText: formatCatalogText(settings.github.default_branch) }
    case 'github.path_template':
      return { valueText: formatCatalogText(settings.github.path_template) }
    case 'github.ca_cert_file':
      return { valueText: formatCatalogText(settings.github.ca_cert_file) }
    case 'github.tls_insecure_skip_verify':
      return { valueText: formatCatalogBoolean(settings.github.tls_insecure_skip_verify) }
    case 'prometheus.enabled':
      return { valueText: formatCatalogBoolean(settings.prometheus.enabled) }
    case 'prometheus.base_url':
      return { valueText: formatCatalogText(settings.prometheus.base_url) }
    case 'prometheus.timeout_seconds':
      return { valueText: formatDraftOrNumber(draft, settings.prometheus.timeout_seconds, 's') }
    case 'prometheus.bearer_token_env_var':
      return { valueText: formatCatalogText(settings.prometheus.bearer_token_env_var) }
    case 'prometheus.allow_label_values':
      return { valueText: formatCatalogBoolean(settings.prometheus.allow_label_values) }
    case 'opensearch.enabled':
      return { valueText: formatCatalogBoolean(Boolean(settings.opensearch?.enabled)) }
    case 'opensearch.base_url':
      return { valueText: formatCatalogText(settings.opensearch?.base_url) }
    case 'opensearch.username':
      return { valueText: formatCatalogText(settings.opensearch?.username) }
    case 'opensearch.password_env_var':
      return { valueText: formatCatalogText(settings.opensearch?.password_env_var) }
    case 'opensearch.bearer_token_env_var':
      return { valueText: formatCatalogText(settings.opensearch?.bearer_token_env_var) }
    case 'opensearch.timeout_seconds':
      return { valueText: formatDraftOrNumber(draft, settings.opensearch?.timeout_seconds ?? 10, 's') }
    case 'grafana.enabled':
      return { valueText: formatCatalogBoolean(Boolean(settings.grafana?.enabled)) }
    case 'grafana.base_url':
      return { valueText: formatCatalogText(settings.grafana?.base_url) }
    case 'grafana.service_account_token_env_var':
      return { valueText: formatCatalogText(settings.grafana?.service_account_token_env_var) }
    case 'grafana.timeout_seconds':
      return { valueText: formatDraftOrNumber(draft, settings.grafana?.timeout_seconds ?? 10, 's') }
    case 'powerbi.enabled':
      return { valueText: formatCatalogBoolean(Boolean(settings.powerbi?.enabled)) }
    case 'powerbi.tenant_id':
      return { valueText: formatCatalogText(settings.powerbi?.tenant_id) }
    case 'powerbi.client_id':
      return { valueText: formatCatalogText(settings.powerbi?.client_id) }
    case 'powerbi.client_secret_env_var':
      return { valueText: formatCatalogText(settings.powerbi?.client_secret_env_var) }
    case 'powerbi.workspace_id':
      return { valueText: formatCatalogText(settings.powerbi?.workspace_id) }
    case 'powerbi.dataset_name':
      return { valueText: formatCatalogText(settings.powerbi?.dataset_name, 'APEX Load Performance Runs') }
    case 'powerbi.auth_base_url':
      return { valueText: formatCatalogText(settings.powerbi?.auth_base_url, 'https://login.microsoftonline.com') }
    case 'powerbi.api_base_url':
      return { valueText: formatCatalogText(settings.powerbi?.api_base_url, 'https://api.powerbi.com/v1.0/myorg') }
    case 'powerbi.dashboard_base_url':
      return { valueText: formatCatalogText(settings.powerbi?.dashboard_base_url, 'Derived from host') }
    case 'powerbi.timeout_seconds':
      return { valueText: formatCatalogNumber(settings.powerbi?.timeout_seconds ?? 30, 's') }
    case 'ai_agent.enabled':
      return { valueText: formatCatalogBoolean(Boolean(settings.ai_agent?.enabled)) }
    case 'ai_agent.provider': {
      const prov = normalizeAIAgentProviderId(settings.ai_agent?.provider)
      return { valueText: formatCatalogOptionLabel('ai_agent.provider', prov), optionValue: prov }
    }
    case 'ai_agent.base_url':
      return { valueText: formatCatalogText(settings.ai_agent?.base_url) }
    case 'ai_agent.model':
      return { valueText: formatCatalogText(settings.ai_agent?.model) }
    case 'ai_agent.api_key_env_var':
      return { valueText: formatCatalogText(settings.ai_agent?.api_key_env_var, 'Not set') }
    case 'ai_agent.stored_api_key':
      return { valueText: settings.ai_agent?.has_stored_api_key ? 'Key saved' : 'Not set' }
    case 'ai_agent.ca_cert_file':
      return { valueText: formatCatalogText(settings.ai_agent?.ca_cert_file, 'Not set') }
    case 'ai_agent.timeout_seconds':
      return { valueText: formatCatalogNumber(settings.ai_agent?.timeout_seconds ?? 30, 's') }
    case 'ai_agent.max_tokens':
      return { valueText: formatCatalogNumber(settings.ai_agent?.max_tokens ?? 2048) }
    case 'ai_agent.temperature':
      return {
        valueText: settings.ai_agent?.temperature === undefined
          ? 'Provider default'
          : formatCatalogNumber(settings.ai_agent.temperature),
      }
    case 'ai_agent.system_prompt':
      return { valueText: formatCatalogText(settings.ai_agent?.system_prompt, 'None') }
    case 'admin_support.enabled':
      return { valueText: formatCatalogBoolean(Boolean(settings.admin_support?.enabled)) }
    case 'admin_support.dashboard_base_url':
      return { valueText: formatCatalogText(settings.admin_support?.dashboard_base_url) }
    case 'admin_support.channel_label':
      return { valueText: formatCatalogText(settings.admin_support?.channel_label, 'Not set') }
    case 'admin_support.guidance':
      return { valueText: formatCatalogText(settings.admin_support?.guidance, 'None') }
    case 'admin_support.entra_auth_mode': {
      const mode = settings.admin_support?.entra_auth_mode === 'workload_identity' ? 'workload_identity' : 'client_secret'
      return { valueText: formatCatalogOptionLabel('admin_support.entra_auth_mode', mode), optionValue: mode }
    }
    case 'admin_support.tenant_id':
      return { valueText: formatCatalogText(settings.admin_support?.tenant_id) }
    case 'admin_support.client_id':
      return { valueText: formatCatalogText(settings.admin_support?.client_id) }
    case 'admin_support.auth_base_url':
      return { valueText: formatCatalogText(settings.admin_support?.auth_base_url, 'https://login.microsoftonline.com') }
    case 'admin_support.scope':
      return { valueText: formatCatalogText(settings.admin_support?.scope, 'https://service.flow.microsoft.com/.default') }
    case 'admin_support.client_secret_env_var':
      return { valueText: formatCatalogText(settings.admin_support?.client_secret_env_var, 'Not set') }
    case 'admin_support.stored_client_secret':
      return { valueText: settings.admin_support?.has_stored_client_secret ? 'Secret saved' : 'Not set' }
    case 'admin_support.webhook_url_env_var':
      return { valueText: formatCatalogText(settings.admin_support?.webhook_url_env_var, 'Not set') }
    case 'admin_support.stored_webhook_url':
      return { valueText: settings.admin_support?.has_stored_webhook_url ? 'URL saved' : 'Not set' }
    case 'admin_support.allow_agent_requests':
      return { valueText: settings.admin_support?.allow_agent_requests ? 'Allowed' : 'Blocked' }
    case 'admin_support.retention_days':
      return { valueText: formatCatalogNumber(settings.admin_support?.retention_days ?? 30, 'days') }
    case 'auth.mode':
      return { valueText: formatAuthMode(settings.auth.mode), optionValue: settings.auth.mode }
    case 'auth.trusted_headers.provider_name':
    case 'auth.oidc.provider_name':
      return { valueText: formatCatalogText(settings.auth.provider_name) }
    case 'auth.login_url':
      return { valueText: formatCatalogText(settings.auth.login_url) }
    case 'auth.trusted_proxy_cidrs':
      return { valueText: settings.auth.trusted_proxy_cidrs?.length ? settings.auth.trusted_proxy_cidrs.join(', ') : 'None' }
    case 'auth.trusted_proxy_secret_env_var':
      return { valueText: formatCatalogText(settings.auth.trusted_proxy_secret_env_var) }
    case 'auth.trusted_headers.logout_url':
    case 'auth.logout_url':
      return { valueText: formatCatalogText(settings.auth.logout_url) }
    case 'auth.user_header':
      return { valueText: formatCatalogText(settings.auth.user_header) }
    case 'auth.name_header':
      return { valueText: formatCatalogText(settings.auth.name_header) }
    case 'auth.email_header':
      return { valueText: formatCatalogText(settings.auth.email_header) }
    case 'auth.roles_header':
      return { valueText: formatCatalogText(settings.auth.roles_header) }
    case 'auth.project_roles_header':
      return { valueText: formatCatalogText(settings.auth.project_roles_header) }
    case 'auth.issuer_url':
      return { valueText: formatCatalogText(settings.auth.issuer_url) }
    case 'auth.client_id':
      return { valueText: formatCatalogText(settings.auth.client_id) }
    case 'auth.client_secret_env_var':
      return { valueText: formatCatalogText(settings.auth.client_secret_env_var) }
    case 'auth.redirect_url':
      return { valueText: formatCatalogText(settings.auth.redirect_url) }
    case 'auth.scopes':
      return { valueText: formatAuthScopes(settings.auth.scopes) || 'None' }
    case 'auth.roles_claim':
      return { valueText: formatCatalogText(settings.auth.roles_claim) }
    case 'auth.project_roles_claim':
      return { valueText: formatCatalogText(settings.auth.project_roles_claim) }
    case 'auth.session_secret_env_var':
      return { valueText: formatCatalogText(settings.auth.session_secret_env_var) }
    case 'script_imports.allow_source_secret_migration':
      return { valueText: settings.script_imports.allow_source_secret_migration ? 'Allowed' : 'Blocked' }
    default:
      return { valueText: 'Configured in panel' }
  }
}

function formatOptionalLimitDraft(
  draft: string | undefined,
  savedValue: number | undefined,
  unit = '',
): string {
  if (draft === undefined) {
    return formatCatalogNumber(savedValue, unit, 'Unlimited')
  }
  const trimmed = draft.trim()
  if (!trimmed) return 'Unlimited'
  const parsed = Number(trimmed)
  if (Number.isFinite(parsed) && String(parsed) === trimmed) {
    return formatCatalogNumber(parsed, unit, 'Unlimited')
  }
  if (unit === '%') return `${trimmed}%`
  return unit ? `${trimmed} ${unit}` : trimmed
}

function normalizePhaseLatencySignature(rules: DashboardSystemSettings['thresholds']['phase_latency']): string {
  return JSON.stringify(
    (rules ?? []).map(rule => ({
      phase: rule.phase,
      percentile: rule.percentile,
      max_ms: rule.max_ms ?? null,
      stop_consecutive_samples: rule.stop_consecutive_samples || 0,
    })),
  )
}

function normalizeWebhookEventsSignature(events: string[] | undefined): string {
  return JSON.stringify(
    [...new Set((events ?? []).map(item => item.trim()).filter(Boolean))].sort(),
  )
}

export function describeSelectedSettingValues(
  target: SelectedSettingTarget,
  context: SettingsValueResolutionContext,
): ResolvedSettingValueDetails {
  const help = SETTINGS_FIELD_HELP[target.key]
  const sensitive = Boolean(help?.sensitive)

  if (target.key.startsWith('personal.')) {
    const theme = context.theme ?? 'light'
    const prefs = context.personalPreferences ?? { tableRows: 10, motion: 'system' as const }
    const wrap = context.wordWrap ?? true
    if (target.key === 'personal.theme') {
      const label = THEME_OPTIONS.find(o => o.value === theme)?.label || theme
      return { currentValueText: label, defaultValueText: 'Light Theme', activeOptionValue: theme, unsaved: false, nonDefault: theme !== 'light' }
    }
    if (target.key === 'personal.motion') {
      return {
        currentValueText: prefs.motion === 'reduce' ? 'Reduce motion' : 'Follow device preference',
        defaultValueText: 'Follow device preference',
        activeOptionValue: prefs.motion,
        unsaved: false,
        nonDefault: prefs.motion !== 'system',
      }
    }
    if (target.key === 'personal.table_rows') {
      return {
        currentValueText: `${prefs.tableRows} rows`,
        defaultValueText: '10 rows',
        activeOptionValue: String(prefs.tableRows),
        unsaved: false,
        nonDefault: prefs.tableRows !== 10,
      }
    }
    if (target.key === 'personal.word_wrap') {
      return {
        currentValueText: wrap ? 'Wrap long lines' : 'Scroll horizontally',
        defaultValueText: 'Wrap long lines',
        activeOptionValue: wrap ? 'on' : 'off',
        unsaved: false,
        nonDefault: !wrap,
      }
    }
    const desktopEnabled = Boolean(context.desktopNotificationsEnabled)
    return {
      currentValueText: desktopEnabled ? 'Enabled' : 'Disabled',
      defaultValueText: 'Enabled',
      unsaved: false,
      nonDefault: !desktopEnabled,
    }
  }

  if (target.key === 'domain.name' || target.key === 'domain.description') {
    const saved = target.key === 'domain.name'
      ? (context.selectedDomain?.name || '')
      : (context.selectedDomain?.description || '')
    const current = target.key === 'domain.name'
      ? (context.domainDraftName ?? saved)
      : (context.domainDraftDescription ?? saved)
    const unsaved = current.trim() !== saved.trim()
    return {
      currentValueText: formatCatalogText(current),
      savedValueText: unsaved ? formatCatalogText(saved) : undefined,
      defaultValueText: target.key === 'domain.name' ? 'Required' : 'None',
      unsaved,
      nonDefault: Boolean(current.trim()),
    }
  }

  if (target.key.startsWith('project.')) {
    const saved = context.selectedProject
    if (target.key === 'project.pool_quotas') {
      const count = Object.keys(saved?.settings?.pool_quotas || {}).length
      const savedLabel = count === 0 ? 'None' : `${count} pool quota${count === 1 ? '' : 's'}`
      const dirty = Boolean(context.poolQuotaDraftDirty)
      return {
        currentValueText: dirty
          ? (count === 0 ? 'Pending edits' : `${savedLabel} (pending edits)`)
          : savedLabel,
        savedValueText: dirty ? savedLabel : undefined,
        defaultValueText: 'None',
        unsaved: dirty,
        nonDefault: count > 0 || dirty,
      }
    }
    if (target.key === 'project.redaction_rules') {
      const normalizedSaved = normalizeProjectRedactionRules(
        toDraftRedactionRules(saved?.settings?.redaction_rules),
      )
      const normalizedDraft = context.projectDraftRules !== undefined
        ? normalizeProjectRedactionRules(context.projectDraftRules)
        : undefined
      const draftCount = normalizedDraft ? normalizedDraft.length : normalizedSaved.length
      const savedCount = normalizedSaved.length
      const formatRules = (count: number) => `${count} custom rule${count === 1 ? '' : 's'}`
      const cur = formatRules(draftCount)
      const sav = formatRules(savedCount)
      const contentChanged = normalizedDraft !== undefined
        && JSON.stringify(normalizedDraft) !== JSON.stringify(normalizedSaved)
      const unsaved = contentChanged || draftCount !== savedCount
      return {
        currentValueText: cur,
        savedValueText: unsaved ? sav : undefined,
        defaultValueText: '0 custom rules',
        unsaved,
        nonDefault: draftCount > 0 || unsaved,
      }
    }

    const projectVal = ((): { cur: string; sav: string; def: string; opt?: string } => {
      switch (target.key) {
        case 'project.name':
          return { cur: formatCatalogText(context.projectDraftName ?? saved?.name), sav: formatCatalogText(saved?.name), def: 'Required' }
        case 'project.max_concurrent_tests':
          return { cur: formatOptionalLimitDraft(context.projectDraftMaxConcurrentTests, saved?.settings?.max_concurrent_tests), sav: formatCatalogNumber(saved?.settings?.max_concurrent_tests, '', 'Unlimited'), def: 'Unlimited' }
        case 'project.max_vusers':
          return { cur: formatOptionalLimitDraft(context.projectDraftMaxVUsers, saved?.settings?.max_vusers), sav: formatCatalogNumber(saved?.settings?.max_vusers, '', 'Unlimited'), def: 'Unlimited' }
        case 'project.max_vusers_per_test':
          return { cur: formatOptionalLimitDraft(context.projectDraftMaxVUsersPerTest, saved?.settings?.max_vusers_per_test), sav: formatCatalogNumber(saved?.settings?.max_vusers_per_test, '', 'Unlimited'), def: 'Unlimited' }
        case 'project.max_test_duration_minutes':
          return { cur: formatOptionalLimitDraft(context.projectDraftMaxTestDurationMinutes, saved?.settings?.max_test_duration_minutes, 'min'), sav: formatCatalogNumber(saved?.settings?.max_test_duration_minutes, 'min', 'Unlimited'), def: 'Unlimited' }
        case 'project.github.enabled':
          return { cur: formatCatalogBoolean(context.projectDraftGitHubEnabled), sav: formatCatalogBoolean(saved?.settings?.github?.enabled), def: 'Disabled' }
        case 'project.github.allowed_repos':
          return {
            cur: formatCatalogText(splitListDraft(context.projectDraftGitHubAllowedRepos ?? '').join(', '), 'Any'),
            sav: formatCatalogText((saved?.settings?.github?.allowed_repos || []).map(item => item.trim()).filter(Boolean).join(', '), 'Any'),
            def: 'Any',
          }
        case 'project.github.allowed_branches':
          return {
            cur: formatCatalogText(splitListDraft(context.projectDraftGitHubAllowedBranches ?? '').join(', '), 'Any'),
            sav: formatCatalogText((saved?.settings?.github?.allowed_branches || []).map(item => item.trim()).filter(Boolean).join(', '), 'Any'),
            def: 'Any',
          }
        case 'project.github.path_template':
          return { cur: formatCatalogText(context.projectDraftGitHubPathTemplate, 'Deployment default'), sav: formatCatalogText(saved?.settings?.github?.path_template, 'Deployment default'), def: 'Deployment default' }
        case 'project.github.default_repo':
          return { cur: formatCatalogText(context.projectDraftGitHubDefaultRepo, 'Deployment default'), sav: formatCatalogText(saved?.settings?.github?.default_repo, 'Deployment default'), def: 'Deployment default' }
        case 'project.github.default_branch':
          return { cur: formatCatalogText(context.projectDraftGitHubDefaultBranch, 'Deployment default'), sav: formatCatalogText(saved?.settings?.github?.default_branch, 'Deployment default'), def: 'Deployment default' }
        case 'project.github.default_sync_directory':
          return { cur: formatCatalogText(context.projectDraftGitHubSyncDirectory), sav: formatCatalogText(saved?.settings?.github?.default_sync_directory), def: 'Not set' }
        case 'project.github.automation_identity':
          return { cur: formatCatalogText(context.projectDraftGitHubAutomationIdentity), sav: formatCatalogText(saved?.settings?.github?.automation_identity), def: 'Not set' }
        case 'project.github.app_installation_id':
          return { cur: formatCatalogText(context.projectDraftGitHubAppInstallation), sav: formatCatalogText(saved?.settings?.github?.app_installation_id ? String(saved.settings.github.app_installation_id) : ''), def: 'Not set' }
        case 'project.github.require_pull_request':
          return { cur: formatCatalogBoolean(context.projectDraftGitHubRequirePR ?? true), sav: formatCatalogBoolean(saved?.settings?.github?.require_pull_request ?? true), def: 'Enabled' }
        case 'project.github.allow_direct_commit':
          return { cur: formatCatalogBoolean(context.projectDraftGitHubAllowDirect), sav: formatCatalogBoolean(saved?.settings?.github?.allow_direct_commit), def: 'Disabled' }
        case 'project.github.allow_import':
          return { cur: formatCatalogBoolean(context.projectDraftGitHubAllowImport ?? true), sav: formatCatalogBoolean(saved?.settings?.github?.allow_import ?? true), def: 'Enabled' }
        case 'project.github.allow_push':
          return { cur: formatCatalogBoolean(context.projectDraftGitHubAllowPush ?? true), sav: formatCatalogBoolean(saved?.settings?.github?.allow_push ?? true), def: 'Enabled' }
        case 'project.github.bulk_sync_enabled':
          return { cur: formatCatalogBoolean(context.projectDraftGitHubBulkSync), sav: formatCatalogBoolean(saved?.settings?.github?.bulk_sync_enabled), def: 'Disabled' }
        case 'project.github.auto_sync_enabled':
          return { cur: formatCatalogBoolean(context.projectDraftGitHubAutoSync), sav: formatCatalogBoolean(saved?.settings?.github?.auto_sync_enabled), def: 'Disabled' }
        case 'project.github.checks_enabled':
          return { cur: formatCatalogBoolean(context.projectDraftGitHubChecks), sav: formatCatalogBoolean(saved?.settings?.github?.checks_enabled), def: 'Disabled' }
        default:
          return { cur: 'Not set', sav: 'Not set', def: 'Not set' }
      }
    })()
    const unsaved = projectVal.cur !== projectVal.sav
    return {
      currentValueText: projectVal.cur,
      savedValueText: unsaved ? projectVal.sav : undefined,
      defaultValueText: projectVal.def,
      activeOptionValue: projectVal.opt,
      unsaved,
      nonDefault: projectVal.cur !== projectVal.def,
    }
  }

  if (context.deploymentState === 'loading' || context.deploymentState === 'unavailable' || context.deploymentState === 'restricted' || context.deploymentRestricted) {
    const def = resolveFieldRawForSystem(target.key, DEFAULT_SETTINGS, {}, target.rowIndex)
    return {
      currentValueText: context.deploymentState === 'loading' ? 'Loading…' : context.deploymentState === 'unavailable' ? 'Unavailable' : 'Restricted',
      savedValueText: undefined,
      defaultValueText: sensitive ? undefined : def.valueText,
      activeOptionValue: undefined,
      unsaved: false,
      nonDefault: false,
    }
  }

  const currentSettings = context.settings ?? DEFAULT_SETTINGS
  const savedSettings = context.savedSettings ?? currentSettings
  const drafts = context.capacityFieldDrafts ?? {}

  const live = resolveFieldRawForSystem(target.key, currentSettings, drafts, target.rowIndex)
  const saved = resolveFieldRawForSystem(target.key, savedSettings, {}, target.rowIndex)
  const def = resolveFieldRawForSystem(target.key, DEFAULT_SETTINGS, {}, target.rowIndex)

  const idx = target.rowIndex ?? 0
  const isNewIndexedRow = (target.key.startsWith('notifications.webhooks.')
    && Boolean(currentSettings.notifications.webhooks[idx])
    && !savedSettings.notifications.webhooks[idx])
    || (target.key.startsWith('capacity_planning.reservations.')
      && Boolean(currentSettings.capacity_planning.reservations?.[idx])
      && !savedSettings.capacity_planning.reservations?.[idx])

  const rawContentChanged = (target.key === 'metric_slas.defaults'
    && JSON.stringify(currentSettings.metric_slas?.defaults ?? []) !== JSON.stringify(savedSettings.metric_slas?.defaults ?? []))
    || (target.key === 'thresholds.phase_latency'
    && normalizePhaseLatencySignature(currentSettings.thresholds.phase_latency)
      !== normalizePhaseLatencySignature(savedSettings.thresholds.phase_latency))
    || (target.key === 'notifications.webhooks.events'
      && normalizeWebhookEventsSignature(currentSettings.notifications.webhooks[idx]?.events)
        !== normalizeWebhookEventsSignature(savedSettings.notifications.webhooks[idx]?.events))

  const unsaved = live.valueText !== saved.valueText || rawContentChanged || isNewIndexedRow
  const nonDefault = sensitive
    ? live.valueText !== 'Not set'
    : live.valueText !== def.valueText

  return {
    currentValueText: live.valueText,
    savedValueText: !sensitive && unsaved && !isNewIndexedRow ? saved.valueText : undefined,
    defaultValueText: sensitive ? undefined : def.valueText,
    activeOptionValue: live.optionValue,
    unsaved,
    nonDefault,
  }
}
