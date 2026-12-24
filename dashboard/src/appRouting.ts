import { isAccessView, type AccessView } from './components/accessDestinations'
import { API_GUIDE_DEFAULT_PAGE, isApiGuideContentPageID, type ApiGuideContentPageID } from './apiGuideRouteIds'
import type { NavPage } from './components/Sidebar'
import { isScriptImportLauncher, LEGACY_IMPORT_ROUTE_LAUNCHER, normalizeScriptEditorTab, normalizeScriptImportLauncher, normalizeScriptImportMode } from './scriptImportLaunchers'
import { isSharedAssetsSection, isTestDataKind, LEGACY_LIVE_TABLES_SECTION, sanitizeReturnToOrigin, type SharedAssetsSection, type TestDataKind } from './components/sharedAssetsNavigation'
import type { ScenarioWizardStep } from './components/scenarioWizardUtils'
import { settingsDestination, settingsOwner, sharedAssetsKindForSetting, sharedAssetsSectionForSetting } from './components/settingsNavigation'
import { isCompletedTestStatus } from './utils/testStatusUtils'

export type AppWorkspaceScope = {
  projectId?: string
  applicationId?: string
  releaseId?: string
}

export type AppView = AppWorkspaceScope & (
  | { page: Exclude<NavPage, 'command-center' | 'new-test' | 'scripts' | 'shared-assets' | 'tests' | 'docs' | 'monitoring' | 'settings' | 'access' | 'repository' | 'activity' | 'results'> }
  | { page: 'shared-assets'; section?: SharedAssetsSection; resourceId?: string; kind?: TestDataKind; returnTo?: string }
  | { page: 'results'; resultsQuery?: string }
  | { page: 'activity'; activityQuery?: string }
  | { page: 'settings' | 'access' | 'repository'; setting?: string; returnTo?: string; resourceId?: string; accessView?: AccessView }
  | { page: 'monitoring'; category?: MonitoringCategoryID; returnTo?: string }
  | { page: 'docs'; guidePage?: ApiGuideContentPageID; guideArticle?: string; guideSection?: string }
  | { page: 'command-center'; testId?: string; ccView?: CommandCenterRouteView; ccTab?: CommandCenterRouteTab }
  // reportViewQuery is the report's view state (timeline graphs, transaction
  // scope, zoom window, scoreboard sort and filter, load-stage view) as a query
  // of REPORT_VIEW_QUERY_KEYS; runReport/reportViewState gives it its types.
  | { page: 'report'; testId: string; lens?: ReportLens; compare?: string; comparisonId?: string; section?: ReportSection; transaction?: string; population?: 'action' | 'transaction' | 'unknown'; focus?: ReportFocus; reportViewQuery?: string } & RootCauseRouteState
  // scenarioId opens that scenario in the builder, at scenarioStep when given.
  // scenarioDraftId opens that project scenario draft in the builder.
  // scenarioRunTab names a Run settings tab other than the scenario's own
  // sections; it is kept only with scenarioStep 'run'.
  | { page: 'tests'; scenarioView?: 'library' | 'builder' | 'inspect' | 'plans'; scenarioId?: string; scenarioStep?: ScenarioWizardStep; scenarioRunTab?: ScenarioRunTab; scenarioDraftId?: string; returnTo?: string }
  | { page: 'new-test'; scenarioId?: string; prefillStartLocal?: string }
  // The Script builder's steps are routes of one page: the builder (create,
  // with its workflow and Start new category), Recording Studio (record,
  // with its method and optional open session) and an unsaved draft (draft,
  // which a reload cannot restore and so opens the builder).
  | { page: 'scripts'; mode?: 'list' | 'create' | 'record' | 'draft' | 'edit' | 'import'; scriptId?: string; scriptWorkspace?: 'author' | 'debug'; scriptTab?: string; scriptDataSource?: string; scriptParameter?: string; importLauncher?: string; importMode?: string; workflow?: ScriptsBuilderWorkflow; category?: ScriptsBuilderCategory; method?: ScriptsRecordMethod; session?: string; returnTo?: string }
  | { page: 'swagger'; search?: string; category?: string; method?: string; access?: 'my' }
  | { page: 'recorder-panel'; sessionId: string; folderId?: string }
  | { page: 'test'; testId: string; tab?: TestWorkspaceTabID }
)

const NAV_PAGES: NavPage[] = [
  'dashboard',
  'command-center',
  'repository',
  'tests',
  'new-test',
  'scripts',
  'shared-assets',
  'results',
  'activity',
  'monitoring',
  'fleet',
  'schedules',
  'docs',
  'access',
  'settings',
]

const SCRIPT_MODES = ['list', 'create', 'record', 'draft', 'edit', 'import'] as const
export type ScriptsBuilderWorkflow = 'existing' | 'start-new' | 'source'
export type ScriptsBuilderCategory = 'templates' | 'editors' | 'blocks'
export type ScriptsRecordMethod = 'browser' | 'proxy' | 'device'
const SCRIPTS_BUILDER_WORKFLOWS: readonly ScriptsBuilderWorkflow[] = ['existing', 'start-new', 'source']
const SCRIPTS_BUILDER_CATEGORIES: readonly ScriptsBuilderCategory[] = ['templates', 'editors', 'blocks']
const SCRIPTS_RECORD_METHODS: readonly ScriptsRecordMethod[] = ['browser', 'proxy', 'device']
// The Scripts page's steps, the ones it moves between without remounting,
// by depth: the library, the Script builder, Recording Studio or an importer
// (both opened from the builder), and an unsaved draft (which can open from
// any of them). A saved script's editor is a route of its own.
const SCRIPTS_PAGE_STEP_DEPTH = { list: 0, create: 1, record: 2, import: 2, draft: 3 } as const
export type ScriptsPageStep = keyof typeof SCRIPTS_PAGE_STEP_DEPTH

/** The page step a scripts route names, or null for a saved script's editor. */
export function scriptsPageStep(view: AppView): ScriptsPageStep | null {
  if (view.page !== 'scripts') return null
  if (!view.mode) return 'list'
  return view.mode === 'edit' ? null : view.mode
}

/** How deep a page step sits; a step deeper than the current one is a new history entry. */
export function scriptsPageStepDepth(step: ScriptsPageStep): number {
  return SCRIPTS_PAGE_STEP_DEPTH[step]
}
const SCENARIO_VIEWS = ['library', 'builder', 'inspect', 'plans'] as const
const SCENARIO_STEPS: readonly ScenarioWizardStep[] = ['scripts', 'source', 'run', 'data', 'review']
export type ScenarioRunTab = 'runtime' | 'parameters' | 'monitoring' | 'infrastructure'
const SCENARIO_RUN_TABS: readonly ScenarioRunTab[] = ['runtime', 'parameters', 'monitoring', 'infrastructure']
const TEST_WORKSPACE_TABS = ['scenario', 'scripts', 'inputs', 'infrastructure', 'datasources', 'overview', 'diagnostics', 'configuration', 'control', 'graphs', 'archive', 'action-summary', 'load-impact', 'transaction-drilldown'] as const
export const ADVANCED_RUN_DETAILS_TABS = ['scenario', 'scripts', 'inputs', 'infrastructure', 'datasources'] as const
export type AdvancedRunDetailsTabID = typeof ADVANCED_RUN_DETAILS_TABS[number]

/** Map canonical and legacy `#/test/{id}?tab=` values to the 5 setup-only Advanced run details tabs. */
export function normalizeAdvancedRunDetailsTab(tab?: string | null): AdvancedRunDetailsTabID {
  switch (tab) {
    case 'scripts':
      return 'scripts'
    case 'inputs':
      return 'inputs'
    case 'infrastructure':
      return 'infrastructure'
    case 'datasources':
    case 'diagnostics':
    case 'graphs':
      return 'datasources'
    case 'scenario':
    case 'overview':
    case 'control':
    case 'configuration':
    default:
      return 'scenario'
  }
}
const MONITORING_CATEGORIES = ['overview', 'telemetry', 'alerts'] as const
// Activity filters and page travel in the URL so a reload or link keeps them.
// Content inside a report section that an old archive-tab link pointed at;
// the report opens and scrolls to it.
// ReportFocus names the report content a link opens and scrolls to: an
// archive view, the system-under-test monitor evidence (Infrastructure),
// Setup's telemetry view, a part of the root-cause panel (the panel, its
// largest changes, its evidence coverage or its limitations), the time
// anatomy, the connection card, the scalability curve, or the load
// generators card.
// A link that names no section, or an old one, lands on its card's section.
export type ReportFocus = 'action-summary' | 'load-impact' | 'transaction-drilldown' | 'monitor-evidence' | 'telemetry' | 'time-anatomy' | 'load-generators' | 'root-cause' | 'rca-changes' | 'rca-coverage' | 'rca-limitations' | 'scalability' | 'connection-reuse'
const REPORT_FOCUS_SECTION: Record<ReportFocus, ReportSection> = {
  'action-summary': 'performance', 'load-impact': 'performance', 'transaction-drilldown': 'time', 'monitor-evidence': 'infrastructure', telemetry: 'setup',
  'time-anatomy': 'time', 'load-generators': 'infrastructure', 'root-cause': 'time', 'rca-changes': 'time', 'rca-coverage': 'time', 'rca-limitations': 'time',
  scalability: 'performance', 'connection-reuse': 'time',
}
const ownKey = (record: object, key: unknown) => typeof key === 'string' && Object.prototype.hasOwnProperty.call(record, key)
const isReportFocus = (value: unknown): value is ReportFocus => ownKey(REPORT_FOCUS_SECTION, value)

// Command Center's analysis tools are part of the address so a reload or a
// shared link reopens the same view (operations is the default).
export type CommandCenterRouteView = 'analysis' | 'wall'
const COMMAND_CENTER_ROUTE_VIEWS: readonly CommandCenterRouteView[] = ['analysis', 'wall']
export type CommandCenterRouteTab = 'groups' | 'transactions' | 'errors' | 'infrastructure' | 'metric_slas' | 'diagnostics' | 'live-tables'
const COMMAND_CENTER_ROUTE_TABS: readonly CommandCenterRouteTab[] = ['groups', 'transactions', 'errors', 'infrastructure', 'metric_slas', 'diagnostics', 'live-tables']

export const ACTIVITY_QUERY_KEYS = ['q', 'actor', 'type', 'action', 'after', 'before', 'page'] as const
export const RESULTS_QUERY_KEYS = ['q', 'from', 'to', 'releaseFilter', 'status', 'archive', 'baseline', 'source', 'view', 'sort', 'dir', 'inspect', 'compare'] as const
// The report's view state. None of these is a report route key already
// (section, lens, compare, comparison_id, transaction, population, focus, the
// root-cause analysis/rev/hypothesis/window, or the workspace scope).
export const REPORT_VIEW_QUERY_KEYS = ['graphs', 'tx', 'txonly', 'from', 'to', 'vmin', 'vmax', 'sort', 'result', 'stage', 'kpimode'] as const

function filterQueryFromParams(params: URLSearchParams, keys: readonly string[], limit = 240): string {
  const query = new URLSearchParams()
  for (const key of keys) {
    const value = params.get(key)
    if (value) query.set(key, value.slice(0, key === 'compare' ? 600 : limit))
  }
  return query.toString()
}

function activityQueryFromParams(params: URLSearchParams): string {
  return filterQueryFromParams(params, ACTIVITY_QUERY_KEYS)
}

function resultsQueryFromParams(params: URLSearchParams): string {
  return filterQueryFromParams(params, RESULTS_QUERY_KEYS)
}
// RootCauseRouteState is a root-cause investigation's shareable state: the
// analysis and its revision, the hypothesis being investigated and the time
// window in focus (two RFC 3339 times joined by "~").
export interface RootCauseRouteState {
  analysis?: string
  rev?: string
  hypothesis?: string
  window?: string
}

const ROOT_CAUSE_ID = /^[A-Za-z0-9._:-]{1,128}$/
const ROOT_CAUSE_WINDOW = /^[0-9T:.+Z-]{10,40}~[0-9T:.+Z-]{10,40}$/

export function rootCauseRouteState(params: URLSearchParams): RootCauseRouteState {
  const analysis = params.get('analysis') || ''
  const rev = params.get('rev') || ''
  const hypothesis = params.get('hypothesis') || ''
  const window = params.get('window') || ''
  return {
    ...(ROOT_CAUSE_ID.test(analysis) ? { analysis } : {}),
    ...(/^[0-9]{1,9}$/.test(rev) ? { rev } : {}),
    ...(ROOT_CAUSE_ID.test(hypothesis) ? { hypothesis } : {}),
    ...(ROOT_CAUSE_WINDOW.test(window) ? { window } : {}),
  }
}

export const REPORT_SECTIONS = ['verdict', 'performance', 'time', 'errors', 'infrastructure', 'setup', 'browser', 'device', 'comparison'] as const
export type ReportSection = typeof REPORT_SECTIONS[number]
// Earlier section names, read from old links and never written. An old link
// to the evidence view opens Setup on its telemetry view.
const REPORT_SECTION_ALIASES: Record<string, ReportSection> = {
  summary: 'verdict', diagnostics: 'time', evidence: 'setup', execution: 'setup', workload: 'performance', 'setup-evidence': 'setup', 'load-impact': 'performance',
}
export const REPORT_LENSES = ['executive', 'engineer', 'audit'] as const

export type TestWorkspaceTabID = typeof TEST_WORKSPACE_TABS[number]
export type MonitoringCategoryID = typeof MONITORING_CATEGORIES[number]
export type ReportLens = typeof REPORT_LENSES[number]

const ARCHIVE_TEST_WORKSPACE_TABS = ['archive', 'action-summary', 'load-impact', 'transaction-drilldown'] as const satisfies readonly TestWorkspaceTabID[]

export const APP_HISTORY_INDEX_KEY = '__apexloadHistoryIndex'

export function isArchiveTestWorkspaceTab(value: string | null | undefined): value is typeof ARCHIVE_TEST_WORKSPACE_TABS[number] {
  return ARCHIVE_TEST_WORKSPACE_TABS.includes(value as typeof ARCHIVE_TEST_WORKSPACE_TABS[number])
}

export function navPageForAppView(view: AppView): NavPage {
  if (view.page === 'test') {
    return isArchiveTestWorkspaceTab(view.tab) ? 'results' : 'command-center'
  }
  if (view.page === 'report') return 'results'
  if (view.page === 'swagger') return 'docs'
  if (view.page === 'recorder-panel') return 'scripts'
  // Fleet and Schedules are Monitoring tabs, so Monitoring stays the current nav item.
  if (view.page === 'fleet' || view.page === 'schedules') return 'monitoring'
  return view.page
}

export function readAppHistoryIndex(state: unknown): number | null {
  if (!state || typeof state !== 'object') return null
  const index = (state as Record<string, unknown>)[APP_HISTORY_INDEX_KEY]
  return typeof index === 'number' && Number.isInteger(index) && index >= 0 ? index : null
}

export function withAppHistoryIndex(state: unknown, index: number): Record<string, unknown> {
  const existing = state && typeof state === 'object' && !Array.isArray(state)
    ? state as Record<string, unknown>
    : {}
  return {
    ...existing,
    [APP_HISTORY_INDEX_KEY]: Math.max(0, Math.trunc(index)),
  }
}

function cleanSegment(value: string | undefined) {
  if (!value) return ''
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}

function isNavPage(value: string): value is NavPage {
  return NAV_PAGES.includes(value as NavPage)
}

function isScriptMode(value: string | null): value is NonNullable<Extract<AppView, { page: 'scripts' }>['mode']> {
  return SCRIPT_MODES.includes(value as NonNullable<Extract<AppView, { page: 'scripts' }>['mode']>)
}

function isScenarioView(value: string | null): value is NonNullable<Extract<AppView, { page: 'tests' }>['scenarioView']> {
  return SCENARIO_VIEWS.includes(value as NonNullable<Extract<AppView, { page: 'tests' }>['scenarioView']>)
}

export function isTestWorkspaceTab(value: string | null): value is TestWorkspaceTabID {
  return TEST_WORKSPACE_TABS.includes(value as TestWorkspaceTabID)
}

function isMonitoringCategory(value: string | null): value is MonitoringCategoryID {
  return MONITORING_CATEGORIES.includes(value as MonitoringCategoryID)
}

export function isReportLens(value: string | null | undefined): value is ReportLens {
  return REPORT_LENSES.includes(value as ReportLens)
}

function workspaceScopeFromParams(params: URLSearchParams): AppWorkspaceScope {
  const projectId = params.get('projectId') || params.get('project') || undefined
  const applicationId = params.get('applicationId') || params.get('application') || undefined
  const releaseId = params.get('releaseId') || params.get('release') || undefined
  return {
    ...(projectId ? { projectId } : {}),
    ...(applicationId ? { applicationId } : {}),
    ...(releaseId ? { releaseId } : {}),
  }
}

function appendWorkspaceScope(params: URLSearchParams, view: AppView) {
  if (view.projectId) params.set('projectId', view.projectId)
  if (view.applicationId) params.set('applicationId', view.applicationId)
  if (view.releaseId) params.set('releaseId', view.releaseId)
}

export function parseAppViewFromHash(hash: string): AppView {
  const route = hash.replace(/^#/, '').replace(/^\/+/, '')
  const [pathPart, queryString = ''] = route.split('?')
  const segments = pathPart.split('/').filter(Boolean).map(cleanSegment)
  const page = segments[0] || 'dashboard'
  const params = new URLSearchParams(queryString)
  const workspaceScope = workspaceScopeFromParams(params)

  if (page === 'test' && segments[1]) {
    const tab = params.get('tab')
    return {
      page: 'test',
      testId: segments[1],
      ...(isTestWorkspaceTab(tab) ? { tab } : {}),
      ...workspaceScope,
    }
  }

  if (page === 'new-test') {
    const scenarioId = params.get('scenarioId') || params.get('scenario') || undefined
    const prefillStartLocal = params.get('prefillStartLocal') || undefined
    return {
      page: 'new-test',
      ...(scenarioId ? { scenarioId } : {}),
      ...(prefillStartLocal ? { prefillStartLocal } : {}),
      ...workspaceScope,
    }
  }

  if (page === 'tests') {
    const scenarioView = params.get('view')
    const scenarioId = params.get('scenarioId')?.trim() || undefined
    const scenarioStep = SCENARIO_STEPS.find(step => step === params.get('step'))
    const scenarioRunTab = scenarioStep === 'run' ? SCENARIO_RUN_TABS.find(tab => tab === params.get('runTab')) : undefined
    const stepScope = { ...(scenarioStep ? { scenarioStep } : {}), ...(scenarioRunTab ? { scenarioRunTab } : {}) }
    const returnTo = sanitizeReturnToOrigin(params.get('returnTo'), 'tests')
    const returnScope = returnTo ? { returnTo } : {}
    // A scenario opens in the builder (or read-only inspect view); the library and plans name none.
    if (scenarioId && scenarioView === 'inspect') {
      return { page: 'tests', scenarioView: 'inspect', scenarioId, ...returnScope, ...workspaceScope }
    }
    if (scenarioId && (!scenarioView || scenarioView === 'builder')) {
      return { page: 'tests', scenarioView: 'builder', scenarioId, ...stepScope, ...returnScope, ...workspaceScope }
    }
    const scenarioDraftId = params.get('draftId')?.trim() || params.get('scenarioDraftId')?.trim() || undefined
    if (scenarioDraftId && (!scenarioView || scenarioView === 'builder')) {
      return { page: 'tests', scenarioView: 'builder', scenarioDraftId, ...stepScope, ...returnScope, ...workspaceScope }
    }
    if (scenarioView === 'builder') {
      return { page: 'tests', scenarioView: 'builder', ...stepScope, ...returnScope, ...workspaceScope }
    }
    if (scenarioView === 'inspect') {
      return { page: 'tests', scenarioView: 'library', ...returnScope, ...workspaceScope }
    }
    return {
      page: 'tests',
      ...(isScenarioView(scenarioView) ? { scenarioView } : {}),
      ...returnScope,
      ...workspaceScope,
    }
  }

  if (page === 'command-center') {
    const testId = segments[1] || params.get('testId') || undefined
    const ccView = COMMAND_CENTER_ROUTE_VIEWS.find(value => value === params.get('view'))
    const ccTab = COMMAND_CENTER_ROUTE_TABS.find(value => value === params.get('tab'))
    return {
      page: 'command-center',
      ...(testId ? { testId } : {}),
      ...(ccView ? { ccView } : {}),
      ...(ccTab ? { ccTab } : {}),
      ...workspaceScope,
    }
  }

  if (page === 'report' && segments[1]) {
    const rawSection = params.get('section') || params.get('tab')?.toLowerCase() || ''
    const lens = params.get('lens')
    const compare = params.get('compare') || undefined
    const transaction = params.get('transaction') || undefined
    const population = params.get('population')
    const rawFocus = params.get('focus')
    const focus = isReportFocus(rawFocus) ? rawFocus : rawFocus === 'generator-diagnostics' ? 'load-generators' : rawSection === 'load-impact' ? 'load-impact' : rawSection === 'evidence' ? 'telemetry' : undefined
    // A focus opens on the section that hosts its card, whatever section the
    // link names (a card that moved keeps old links working); without a focus,
    // a current section id, then an old one. The page clears the focus on every
    // section change it makes, so a stale focus never pulls the reader back.
    const section = focus ? REPORT_FOCUS_SECTION[focus] : REPORT_SECTIONS.includes(rawSection as ReportSection) ? rawSection as ReportSection : ownKey(REPORT_SECTION_ALIASES, rawSection) ? REPORT_SECTION_ALIASES[rawSection] : undefined
    // Twelve transaction names need more room than a filter value.
    const reportViewQuery = filterQueryFromParams(params, REPORT_VIEW_QUERY_KEYS, 1500)
    return {
      page: 'report',
      testId: segments[1],
      ...rootCauseRouteState(params),
      ...(isReportLens(lens) ? { lens } : {}),
      ...(section ? { section } : {}),
      ...(compare ? { compare } : {}),
      ...(params.get('comparison_id') ? { comparisonId: params.get('comparison_id')! } : {}),
      ...(transaction ? { transaction } : {}),
      ...(population === 'action' || population === 'transaction' || population === 'unknown' ? { population } : {}),
      ...(focus ? { focus } : {}),
      ...(reportViewQuery ? { reportViewQuery } : {}),
      ...workspaceScope,
    }
  }

  if (page === 'shared-assets') {
    const rawSection = params.get('section')
    // Live tables were a section of their own; their addresses open Test data on its live tables.
    const legacyLiveTables = rawSection === LEGACY_LIVE_TABLES_SECTION
    const section: SharedAssetsSection | undefined = legacyLiveTables ? 'test-data' : isSharedAssetsSection(rawSection) ? rawSection : undefined
    const rawKind = params.get('kind')
    // Only Test data (the default section) reads kind; it then names the section.
    const kind: TestDataKind | undefined = legacyLiveTables ? 'live' : (section ?? 'test-data') === 'test-data' && isTestDataKind(rawKind) ? rawKind : undefined
    const resourceId = params.get('resourceId') || undefined
    const validReturnTo = sanitizeReturnToOrigin(params.get('returnTo'), 'shared-assets')
    return {
      page: 'shared-assets',
      ...(kind ? { section: 'test-data' as const, kind } : section ? { section } : {}),
      ...(resourceId ? { resourceId } : {}),
      ...(validReturnTo ? { returnTo: validReturnTo } : {}),
      ...workspaceScope,
    }
  }

  if (page === 'scripts') {
    const mode = params.get('mode')
    // The Scripts page's Shared assets tab held the object repositories and correlation rules.
    if (mode === 'assets') return { page: 'shared-assets', section: 'object-repositories', ...workspaceScope }
    const scriptId = params.get('scriptId') || undefined
    if (mode === 'import') {
      const rawLauncher = params.get('launcher') ?? params.get('importLauncher')
      const launcher = rawLauncher === null ? LEGACY_IMPORT_ROUTE_LAUNCHER : normalizeScriptImportLauncher(rawLauncher)
      if (!launcher) return { page: 'scripts', mode: 'create', workflow: 'source', ...workspaceScope }
      const importMode = rawLauncher === null ? null : normalizeScriptImportMode(params.get('importMode'))
      return { page: 'scripts', mode, importLauncher: launcher, ...(importMode ? { importMode } : {}), ...workspaceScope }
    }
    const workflow = params.get('workflow')
    const category = params.get('category')
    const method = params.get('method')
    const session = params.get('session')?.trim() || undefined
    const editScoped = mode === 'edit' && Boolean(scriptId)
    const rawWorkspace = editScoped ? params.get('workspace') : null
    const rawTab = editScoped ? params.get('tab') : null
    // One-shot focus on a dataset or parameter of the saved script; it opens the data tab.
    const focusParam = (name: string) => {
      const value = editScoped ? params.get(name)?.trim() : undefined
      return value && value.length <= 256 ? value : undefined
    }
    const scriptDataSource = focusParam('dataSource')
    const scriptParameter = focusParam('parameter')
    const normalizedTab = scriptDataSource || scriptParameter ? 'parameter-data' : normalizeScriptEditorTab(rawTab)
    const validReturnTo = sanitizeReturnToOrigin(params.get('returnTo'), 'scripts')
    return {
      page: 'scripts',
      ...(isScriptMode(mode) ? { mode } : {}),
      ...(mode === 'create' && SCRIPTS_BUILDER_WORKFLOWS.includes(workflow as ScriptsBuilderWorkflow) ? { workflow: workflow as ScriptsBuilderWorkflow } : {}),
      ...(mode === 'create' && (workflow === null || workflow === 'start-new') && SCRIPTS_BUILDER_CATEGORIES.includes(category as ScriptsBuilderCategory) ? { category: category as ScriptsBuilderCategory } : {}),
      ...(mode === 'record' && SCRIPTS_RECORD_METHODS.includes(method as ScriptsRecordMethod) ? { method: method as ScriptsRecordMethod } : {}),
      ...(mode === 'record' && session ? { session } : {}),
      ...(scriptId ? { scriptId } : {}),
      ...(rawWorkspace === 'author' || rawWorkspace === 'debug' ? { scriptWorkspace: rawWorkspace } : {}),
      ...(normalizedTab ? { scriptTab: normalizedTab } : {}),
      ...(scriptDataSource ? { scriptDataSource } : {}),
      ...(scriptParameter ? { scriptParameter } : {}),
      ...(validReturnTo ? { returnTo: validReturnTo } : {}),
      ...workspaceScope,
    }
  }

  if (page === 'docs') {
    const guidePage = params.get('guide')
    return {
      page: 'docs',
      ...(isApiGuideContentPageID(guidePage) ? { guidePage } : {}),
      ...(params.get('article') ? { guideArticle: params.get('article')!.slice(0, 160) } : {}),
      ...(params.get('section') ? { guideSection: params.get('section')!.slice(0, 240) } : {}),
      ...workspaceScope,
    }
  }

  if (page === 'settings' || page === 'access' || page === 'repository') {
    const setting = params.get('setting') || undefined
    const returnTo = params.get('returnTo') || ''
    const resourceId = params.get('resourceId') || ''
    // What scripts and scenarios share moved to Shared assets; old addresses open its section there.
    const sharedAssetSection = sharedAssetsSectionForSetting(setting)
    const sharedAssetKind = sharedAssetsKindForSetting(setting)
    const sharedReturnTo = sanitizeReturnToOrigin(returnTo, 'shared-assets')
    if (sharedAssetSection) return { page: 'shared-assets', section: sharedAssetSection, ...(sharedAssetKind ? { kind: sharedAssetKind } : {}), ...(resourceId ? { resourceId } : {}), ...(sharedReturnTo ? { returnTo: sharedReturnTo } : {}), ...workspaceScope }
    const knownSetting = setting ? settingsDestination(setting) : undefined
    const resolvedPage = knownSetting ? (settingsOwner(knownSetting.id) as 'settings' | 'access') : page
    const validReturnTo = sanitizeReturnToOrigin(returnTo, resolvedPage)
    return { page: resolvedPage, ...(resolvedPage === 'access' && !knownSetting && isAccessView(params.get('accessView')) ? { accessView: params.get('accessView') as AccessView } : {}), ...(resourceId ? { resourceId } : {}), ...(setting ? { setting } : {}), ...(validReturnTo ? { returnTo: validReturnTo } : {}), ...workspaceScope }
  }

  if (page === 'monitoring') {
    const category = params.get('category')
    const validReturnTo = sanitizeReturnToOrigin(params.get('returnTo'), 'monitoring')
    // Fleet and Schedules are Monitoring tabs with their own pages; a category
    // link to either opens that page, as the tab itself does.
    if (category === 'fleet' || category === 'schedules') return { page: category, ...workspaceScope }
    return {
      page: 'monitoring',
      ...(isMonitoringCategory(category) && category !== 'overview' ? { category } : {}),
      ...(validReturnTo ? { returnTo: validReturnTo } : {}),
      ...workspaceScope,
    }
  }

  if (page === 'activity') {
    const activityQuery = activityQueryFromParams(params)
    return { page: 'activity', ...(activityQuery ? { activityQuery } : {}), ...workspaceScope }
  }

  if (page === 'results') {
    const resultsQuery = resultsQueryFromParams(params)
    return { page: 'results', ...(resultsQuery ? { resultsQuery } : {}), ...workspaceScope }
  }

  if (page === 'swagger') {
    const search = params.get('search')?.slice(0, 240)
    const category = params.get('category')?.slice(0, 80)
    const method = params.get('method')?.toUpperCase()
    return {
      page: 'swagger',
      ...(search ? { search } : {}),
      ...(category && category !== 'all' ? { category } : {}),
      ...(method && /^(GET|POST|PUT|PATCH|DELETE)$/.test(method) ? { method } : {}),
      ...(params.get('access') === 'my' ? { access: 'my' as const } : {}),
      ...workspaceScope,
    }
  }

  // The former repository-sourced API guide: old bookmarks open its article
  // under the docs address, so the URL names what is shown.
  if (page === 'repository-guide') {
    return { page: 'docs', guideArticle: 'api-workflows', ...workspaceScope }
  }

  if (page === 'recorder-panel') {
    const sessionId = params.get('session') || undefined
    const folderId = params.get('folderId') || undefined
    // The compact recorder panel cannot function without a session. Recover to
    // the script library instead of leaving the normal application shell blank.
    return sessionId
      ? { page: 'recorder-panel', sessionId, ...(folderId ? { folderId } : {}), ...workspaceScope }
      : { page: 'scripts', ...workspaceScope }
  }

  return isNavPage(page) ? { page, ...workspaceScope } : { page: 'dashboard' }
}

const DESKTOP_DEEP_LINK_PAGES = new Set<string>([
  ...NAV_PAGES,
  'report',
  'test',
  'swagger',
  // The legacy repository-guide address still opens (as its docs article).
  'repository-guide',
  'recorder-panel',
])
const DESKTOP_DEEP_LINK_COMMAND_HOSTS = new Set(['app', 'navigate', 'open'])

function normalizedDesktopRoute(candidate: string): string | null {
  const trimmed = candidate.trim()
  if (!trimmed || /^\w+:\/\//.test(trimmed)) return null
  const hash = trimmed.startsWith('#')
    ? trimmed
    : trimmed.startsWith('/')
      ? `#${trimmed}`
      : `#/${trimmed}`
  const route = hash.replace(/^#/, '').replace(/^\/+/, '')
  const first = cleanSegment(route.split(/[/?]/, 1)[0]).toLowerCase()
  return DESKTOP_DEEP_LINK_PAGES.has(first) ? hash.replace(/^#(?!\/)/, '#/') : null
}

// parseDesktopDeepLink accepts only the registered apexload: scheme and a
// small, explicit navigation grammar:
//   apexload://scripts?mode=create       (host/path form)
//   apexload:///test/run-1?tab=archive  (path form)
//   apexload://open#/results            (hash form)
//   apexload://open?route=%23%2Fresults (query form)
// Unknown commands/pages are rejected rather than silently navigating home.
export function parseDesktopDeepLink(raw: string): AppView | null {
  let url: URL
  try {
    url = new URL(raw.trim())
  } catch {
    return null
  }
  if (url.protocol.toLowerCase() !== 'apexload:' || url.username || url.password || url.port) return null

  const host = url.hostname.toLowerCase()
  let candidate = ''
  if (url.hash) {
    candidate = url.hash
  } else if (url.searchParams.has('route')) {
    if (host && !DESKTOP_DEEP_LINK_COMMAND_HOSTS.has(host)) return null
    candidate = url.searchParams.get('route') || ''
  } else if (DESKTOP_DEEP_LINK_COMMAND_HOSTS.has(host)) {
    candidate = `${url.pathname}${url.search}`
  } else {
    candidate = `/${host}${url.pathname}${url.search}`
  }

  const route = normalizedDesktopRoute(candidate)
  return route ? parseAppViewFromHash(route) : null
}

export function viewToLocationHash(view: AppView): string {
  if (view.page === 'shared-assets') {
    const params = new URLSearchParams()
    // The same order as sharedAssetsHrefWithReturn, so a link and the address it becomes match.
    if (view.section || view.kind) params.set('section', view.section ?? 'test-data')
    if (view.kind && (view.section ?? 'test-data') === 'test-data') params.set('kind', view.kind)
    if (view.resourceId) params.set('resourceId', view.resourceId)
    const validReturnTo = sanitizeReturnToOrigin(view.returnTo, 'shared-assets')
    if (validReturnTo) params.set('returnTo', validReturnTo)
    appendWorkspaceScope(params, view)
    return params.size ? `#/shared-assets?${params}` : '#/shared-assets'
  }
  if (view.page === 'settings' || view.page === 'access' || view.page === 'repository') {
    const params = new URLSearchParams()
    if (view.setting) params.set('setting', view.setting)
    if (view.page === 'access' && view.accessView) params.set('accessView', view.accessView)
    if (view.resourceId) params.set('resourceId', view.resourceId)
    const validReturnTo = sanitizeReturnToOrigin(view.returnTo, view.page)
    if (validReturnTo) params.set('returnTo', validReturnTo)
    appendWorkspaceScope(params, view)
    return params.size ? `#/${view.page}?${params}` : `#/${view.page}`
  }

  if (view.page === 'test') {
    const params = new URLSearchParams()
    if (view.tab) params.set('tab', view.tab)
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/test/${encodeURIComponent(view.testId)}?${query}` : `#/test/${encodeURIComponent(view.testId)}`
  }

  if (view.page === 'new-test') {
    const params = new URLSearchParams()
    if (view.scenarioId) params.set('scenarioId', view.scenarioId)
    if (view.prefillStartLocal) params.set('prefillStartLocal', view.prefillStartLocal)
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/new-test?${query}` : '#/new-test'
  }

  if (view.page === 'tests') {
    const params = new URLSearchParams()
    if (view.scenarioView) params.set('view', view.scenarioView)
    if (view.scenarioId) params.set('scenarioId', view.scenarioId)
    if (!view.scenarioId && view.scenarioDraftId) params.set('draftId', view.scenarioDraftId)
    if (view.scenarioView === 'builder' && view.scenarioStep && (!view.scenarioId && !view.scenarioDraftId ? view.scenarioStep !== 'scripts' : true)) {
      params.set('step', view.scenarioStep)
    } else if (view.scenarioId && view.scenarioStep) {
      params.set('step', view.scenarioStep)
    }
    if (params.get('step') === 'run' && view.scenarioRunTab) params.set('runTab', view.scenarioRunTab)
    if (view.returnTo) params.set('returnTo', view.returnTo)
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/tests?${query}` : '#/tests'
  }

  if (view.page === 'command-center') {
    const params = new URLSearchParams()
    if (view.ccView) params.set('view', view.ccView)
    if (view.ccTab) params.set('tab', view.ccTab)
    appendWorkspaceScope(params, view)
    const query = params.toString()
    const path = view.testId ? `#/command-center/${encodeURIComponent(view.testId)}` : '#/command-center'
    return query ? `${path}?${query}` : path
  }

  if (view.page === 'report') {
    const params = new URLSearchParams()
    if (view.section) params.set('section', view.section)
    if (view.lens) params.set('lens', view.lens)
    if (view.compare) params.set('compare', view.compare)
    if (view.comparisonId) params.set('comparison_id', view.comparisonId)
    if (view.transaction) params.set('transaction', view.transaction)
    if (view.population) params.set('population', view.population)
    if (view.analysis) params.set('analysis', view.analysis)
    if (view.rev) params.set('rev', view.rev)
    if (view.hypothesis) params.set('hypothesis', view.hypothesis)
    if (view.window) params.set('window', view.window)
    if (view.focus) params.set('focus', view.focus)
    new URLSearchParams(view.reportViewQuery).forEach((value, key) => {
      if ((REPORT_VIEW_QUERY_KEYS as readonly string[]).includes(key)) params.set(key, value)
    })
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/report/${encodeURIComponent(view.testId)}?${query}` : `#/report/${encodeURIComponent(view.testId)}`
  }

  if (view.page === 'scripts') {
    const params = new URLSearchParams()
    if (view.mode) params.set('mode', view.mode)
    if (view.mode === 'import' && view.importLauncher) {
      params.set('launcher', view.importLauncher)
      if (view.importMode) params.set('importMode', view.importMode)
    }
    if (view.mode === 'create' && view.workflow) params.set('workflow', view.workflow)
    if (view.mode === 'create' && view.category && (!view.workflow || view.workflow === 'start-new')) params.set('category', view.category)
    if (view.mode === 'record' && view.method) params.set('method', view.method)
    if (view.mode === 'record' && view.session) params.set('session', view.session)
    if (view.scriptId) params.set('scriptId', view.scriptId)
    if (view.mode === 'edit' && view.scriptId && view.scriptWorkspace) params.set('workspace', view.scriptWorkspace)
    if (view.mode === 'edit' && view.scriptId && view.scriptTab) params.set('tab', view.scriptTab)
    if (view.mode === 'edit' && view.scriptId && view.scriptDataSource) params.set('dataSource', view.scriptDataSource)
    if (view.mode === 'edit' && view.scriptId && view.scriptParameter) params.set('parameter', view.scriptParameter)
    const validReturnTo = sanitizeReturnToOrigin(view.returnTo, 'scripts')
    if (validReturnTo) params.set('returnTo', validReturnTo)
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/scripts?${query}` : '#/scripts'
  }

  if (view.page === 'docs') {
    const params = new URLSearchParams()
    if (view.guidePage && view.guidePage !== API_GUIDE_DEFAULT_PAGE) params.set('guide', view.guidePage)
    if (view.guideArticle) params.set('article', view.guideArticle)
    if (view.guideSection) params.set('section', view.guideSection)
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/docs?${query}` : '#/docs'
  }

  if (view.page === 'monitoring') {
    const params = new URLSearchParams()
    if (view.category && view.category !== 'overview') params.set('category', view.category)
    const validReturnTo = sanitizeReturnToOrigin(view.returnTo, 'monitoring')
    if (validReturnTo) params.set('returnTo', validReturnTo)
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/monitoring?${query}` : '#/monitoring'
  }

  if (view.page === 'activity') {
    const params = new URLSearchParams(activityQueryFromParams(new URLSearchParams(view.activityQuery || '')))
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/activity?${query}` : '#/activity'
  }

  if (view.page === 'results') {
    const params = new URLSearchParams(resultsQueryFromParams(new URLSearchParams(view.resultsQuery || '')))
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/results?${query}` : '#/results'
  }

  if (view.page === 'swagger') {
    const params = new URLSearchParams()
    if (view.search) params.set('search', view.search)
    if (view.category) params.set('category', view.category)
    if (view.method) params.set('method', view.method)
    if (view.access === 'my') params.set('access', 'my')
    appendWorkspaceScope(params, view)
    const query = params.toString()
    return query ? `#/swagger?${query}` : '#/swagger'
  }

  if (view.page === 'recorder-panel') {
    const params = new URLSearchParams({ session: view.sessionId })
    if (view.folderId) params.set('folderId', view.folderId)
    appendWorkspaceScope(params, view)
    return `#/recorder-panel?${params.toString()}`
  }

  const params = new URLSearchParams()
  appendWorkspaceScope(params, view)
  const query = params.toString()
  return query ? `#/${view.page}?${query}` : `#/${view.page}`
}

export function projectIdForAppView(view: AppView): string | undefined {
  return view.projectId
}

export function workspaceScopeForAppView(view: AppView): AppWorkspaceScope {
  return {
    ...(view.projectId ? { projectId: view.projectId } : {}),
    ...(view.applicationId ? { applicationId: view.applicationId } : {}),
    ...(view.releaseId ? { releaseId: view.releaseId } : {}),
  }
}

/**
 * The scripts route naming what the authoring surface has open, so a refresh,
 * a shared link or Back returns to it: the library, a saved script's editor,
 * a named importer, the Script builder on its workflow and Start new tab,
 * Recording Studio with its method, or an unsaved draft (which a reload
 * cannot restore, so it opens the builder). A surface without a route of its
 * own reopens at the builder, never at the archive importer a bare import
 * route opens.
 */
export function scriptsRouteForAuthoringState(
  state: {
    subView: string
    editingId: string | null
    editingWorkspace?: 'author' | 'debug' | null
    editingTab?: string | null
    importLauncher?: string | null
    importMode?: string | null
    createWorkflow?: ScriptsBuilderWorkflow | null
    createCategory?: ScriptsBuilderCategory | null
    recordMethod?: ScriptsRecordMethod | null
    recordSession?: string | null
  },
  scope: AppWorkspaceScope,
  current?: { scriptWorkspace?: 'author' | 'debug'; scriptTab?: string; returnTo?: string },
): Extract<AppView, { page: 'scripts' }> {
  if (state.subView === 'list') return { page: 'scripts', mode: 'list', ...scope }
  if (state.subView === 'edit' && state.editingId) {
    const normalizedTab = normalizeScriptEditorTab(state.editingTab)
    const keepWorkspace =
      state.editingWorkspace === 'debug'
        ? 'debug'
        : state.editingWorkspace === 'author' && current?.scriptWorkspace === 'author'
          ? 'author'
          : undefined
    const keepTab =
      normalizedTab && (normalizedTab !== 'action-list' || current?.scriptTab === 'action-list')
        ? normalizedTab
        : undefined
    const validReturnTo = sanitizeReturnToOrigin(current?.returnTo, 'scripts')
    return {
      page: 'scripts',
      mode: 'edit',
      scriptId: state.editingId,
      ...(keepWorkspace ? { scriptWorkspace: keepWorkspace } : {}),
      ...(keepTab ? { scriptTab: keepTab } : {}),
      ...(validReturnTo ? { returnTo: validReturnTo } : {}),
      ...scope,
    }
  }
  if (state.importLauncher && isScriptImportLauncher(state.importLauncher)) {
    return { page: 'scripts', mode: 'import', importLauncher: state.importLauncher, ...(state.importMode ? { importMode: state.importMode } : {}), ...scope }
  }
  if (state.subView === 'recorder') {
    return {
      page: 'scripts',
      mode: 'record',
      ...(state.recordMethod ? { method: state.recordMethod } : {}),
      ...(state.recordSession ? { session: state.recordSession } : {}),
      ...scope,
    }
  }
  if (state.subView === 'create') return { page: 'scripts', mode: 'draft', ...scope }
  const workflow = state.createWorkflow || undefined
  return {
    page: 'scripts',
    mode: 'create',
    ...(workflow ? { workflow } : {}),
    ...(state.createCategory && (!workflow || workflow === 'start-new') ? { category: state.createCategory } : {}),
    ...scope,
  }
}

export type ScenarioAuthoringRouteState = {
  view: 'library' | 'builder' | 'inspect' | 'plans'
  scenarioId?: string | null
  scenarioDraftId?: string | null
  scenarioStep?: ScenarioWizardStep | null
  scenarioRunTab?: ScenarioRunTab | null
}

export function scenarioRouteForAuthoringState(
  state: ScenarioAuthoringRouteState,
  scope: AppWorkspaceScope,
): Extract<AppView, { page: 'tests' }> {
  if (state.view === 'plans') {
    return {
      page: 'tests',
      scenarioView: 'plans',
      ...scope,
    }
  }
  if (state.view === 'inspect') {
    const scenarioId = state.scenarioId?.trim() || undefined
    return scenarioId
      ? { page: 'tests', scenarioView: 'inspect', scenarioId, ...scope }
      : { page: 'tests', ...scope }
  }
  if (state.view === 'builder') {
    const scenarioId = state.scenarioId?.trim() || undefined
    const scenarioDraftId = !scenarioId ? state.scenarioDraftId?.trim() || undefined : undefined
    const scenarioStep =
      state.scenarioStep &&
      SCENARIO_STEPS.includes(state.scenarioStep) &&
      state.scenarioStep !== 'scripts'
        ? state.scenarioStep
        : undefined
    return {
      page: 'tests',
      scenarioView: 'builder',
      ...(scenarioId ? { scenarioId } : {}),
      ...(scenarioDraftId ? { scenarioDraftId } : {}),
      ...(scenarioStep ? { scenarioStep } : {}),
      ...(scenarioStep === 'run' && state.scenarioRunTab ? { scenarioRunTab: state.scenarioRunTab } : {}),
      ...scope,
    }
  }
  return {
    page: 'tests',
    ...scope,
  }
}

export function scopeAppViewToWorkspace(view: AppView, scope: AppWorkspaceScope): AppView {
  const next = { ...view }
  delete next.projectId
  delete next.applicationId
  delete next.releaseId
  return {
    ...next,
    ...(scope.projectId ? { projectId: scope.projectId } : {}),
    ...(scope.applicationId ? { applicationId: scope.applicationId } : {}),
    ...(scope.releaseId ? { releaseId: scope.releaseId } : {}),
  } as AppView
}

// Internal navigation inherits the current workspace, but only while each
// parent scope still matches. This prevents a route targeting another project
// or application from accidentally serializing stale child context.
export function mergeAppViewWithWorkspace(view: AppView, current: AppWorkspaceScope): AppView {
  const projectId = view.projectId || current.projectId
  const applicationId = view.applicationId || (
    projectId && projectId === current.projectId ? current.applicationId : undefined
  )
  const releaseId = view.releaseId || (
    applicationId
    && applicationId === current.applicationId
    && projectId === current.projectId
      ? current.releaseId
      : undefined
  )
  return scopeAppViewToWorkspace(view, { projectId, applicationId, releaseId })
}

export function testIdForAppView(view: AppView): string | undefined {
  if (view.page === 'test' || view.page === 'report') return view.testId
  if (view.page === 'command-center') return view.testId
  return undefined
}

export type UnscopedProjectAsset = {
  kind: 'script' | 'scenario' | 'scenario-draft' | 'test'
  id: string
}

export function projectAssetForAppView(view: AppView): UnscopedProjectAsset | null {
  if (view.page === 'scripts' && view.scriptId) return { kind: 'script', id: view.scriptId }
  if (view.page === 'new-test' && view.scenarioId) return { kind: 'scenario', id: view.scenarioId }
  if (view.page === 'tests' && view.scenarioId) return { kind: 'scenario', id: view.scenarioId }
  if (view.page === 'tests' && view.scenarioView === 'builder' && !view.scenarioId && view.scenarioDraftId) {
    return { kind: 'scenario-draft', id: view.scenarioDraftId }
  }
  if (view.page === 'test' || view.page === 'report') return { kind: 'test', id: view.testId }
  if (view.page === 'command-center' && view.testId) return { kind: 'test', id: view.testId }
  return null
}

// Older bookmarks and desktop recents predate project-aware routes. Resolve
// their owning project before mounting an asset page so the currently selected
// project can never be applied to an unrelated script, scenario, or run.
export function unscopedProjectAssetForAppView(view: AppView): UnscopedProjectAsset | null {
  if (projectIdForAppView(view)) return null
  return projectAssetForAppView(view)
}

export function scopeAppViewToProject(view: AppView, projectId: string): AppView {
  if (view.page === 'scripts') return scopeAppViewToWorkspace(view, { projectId })
  if (view.page === 'new-test') return scopeAppViewToWorkspace(view, { projectId })
  if (view.page === 'tests' && (view.scenarioId || (view.scenarioView === 'builder' && view.scenarioDraftId))) {
    return scopeAppViewToWorkspace(view, { projectId })
  }
  if (view.page === 'test') return scopeAppViewToWorkspace(view, { projectId })
  if (view.page === 'report') return scopeAppViewToWorkspace(view, { projectId })
  if (view.page === 'command-center') return scopeAppViewToWorkspace(view, { projectId })
  return view
}

export function recoveryViewForUnscopedProjectAsset(asset: UnscopedProjectAsset): AppView {
  if (asset.kind === 'script') return { page: 'scripts' }
  if (asset.kind === 'scenario' || asset.kind === 'scenario-draft') return { page: 'tests' }
  return { page: 'results' }
}

// A manual workspace-scope change intentionally clears entity identifiers from
// the previous project. Keeping those identifiers would make the destination
// page request an asset that cannot belong to the newly selected project.
export function resetProjectScopedAssetView(view: AppView, projectId?: string): AppView {
  if (view.page === 'tests' && (view.scenarioView === 'builder' || view.scenarioView === 'inspect')) {
    return { page: 'tests', scenarioView: 'library' }
  }
  if (view.page === 'scripts') {
    return {
      page: 'scripts',
      ...(view.mode && view.mode !== 'edit' ? { mode: view.mode } : {}),
      ...(view.mode === 'import' && view.importLauncher ? { importLauncher: view.importLauncher, ...(view.importMode ? { importMode: view.importMode } : {}) } : {}),
      ...(projectId ? { projectId } : {}),
    }
  }
  if (view.page === 'new-test') {
    return {
      page: 'new-test',
      ...(view.prefillStartLocal ? { prefillStartLocal: view.prefillStartLocal } : {}),
      ...(projectId ? { projectId } : {}),
    }
  }
  if (view.page === 'command-center') {
    return { page: 'command-center', ...(projectId ? { projectId } : {}) }
  }
  if (view.page === 'test') {
    if (isArchiveTestWorkspaceTab(view.tab)) return { page: 'results' }
    return { page: 'command-center', ...(projectId ? { projectId } : {}) }
  }
  if (view.page === 'report') return { page: 'results' }
  if (view.page === 'results') return { page: 'results', ...(projectId ? { projectId } : {}) }
  // Activity filters and paging belong to the project they were set in.
  if (view.page === 'activity') return { page: 'activity', ...(projectId ? { projectId } : {}) }
  // The section and Test data's filter stay; the pool, table or application it named belongs to the previous project.
  if (view.page === 'shared-assets') return { page: 'shared-assets', ...(view.section ? { section: view.section } : {}), ...(view.kind ? { kind: view.kind } : {}), ...(projectId ? { projectId } : {}) }
  return view
}

export function normalizeReportViewForFeatureFlag(view: AppView, runReportEnabled: boolean): AppView {
  if (runReportEnabled || view.page !== 'report') return view
  return {
    page: 'test',
    testId: view.testId,
    tab: 'archive',
    ...workspaceScopeForAppView(view),
  }
}

interface GuardedRouteChangeOptions {
  currentView: AppView
  locationHash: string
  hasDirtyGuard: () => boolean
  runGuarded: (proceed: () => void) => void
  restoreHash: (hash: string) => void
  applyView: (view: AppView) => void
}

export function handleGuardedRouteChange({
  currentView,
  locationHash,
  hasDirtyGuard,
  runGuarded,
  restoreHash,
  applyView,
}: GuardedRouteChangeOptions) {
  const nextView = parseAppViewFromHash(locationHash)
  const nextHash = viewToLocationHash(nextView)
  const currentHash = viewToLocationHash(currentView)
  if (currentHash === nextHash) return

  const proceed = () => applyView(nextView)
  if (!hasDirtyGuard()) {
    proceed()
    return
  }

  if (locationHash !== currentHash) {
    restoreHash(currentHash)
  }
  runGuarded(proceed)
}

/** Preserve old bookmarks while keeping ended runs in the Results workspace. */
export function terminalRunReportView(view: AppView, status: string, enabled: boolean): AppView {
  if (!enabled || !isCompletedTestStatus(status)) return view
  if (view.page !== 'test' && view.page !== 'command-center') return view
  if (!view.testId) return view
  // A run's overview (and Command Center) hands over to the report's Verdict;
  // its configuration and control tabs to Setup & evidence.
  const sections: Partial<Record<TestWorkspaceTabID, ReportSection>> = {
    scenario: 'setup', scripts: 'setup', inputs: 'setup', datasources: 'infrastructure',
    overview: 'verdict', configuration: 'setup', infrastructure: 'infrastructure', control: 'setup', graphs: 'performance', diagnostics: 'time',
    archive: 'setup', 'action-summary': 'performance', 'load-impact': 'performance', 'transaction-drilldown': 'time',
  }
  const focus = view.page === 'test' && isReportFocus(view.tab) ? view.tab : view.page === 'test' && view.tab === 'archive' ? 'telemetry' : undefined
  return { page: 'report', testId: view.testId, ...workspaceScopeForAppView(view),
    section: view.page === 'test' && view.tab ? sections[view.tab] || 'verdict' : view.page === 'command-center' && view.ccView === 'wall' ? 'performance' : 'verdict',
    ...(focus ? { focus } : {}) }
}
