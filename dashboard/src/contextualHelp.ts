import { isArchiveTestWorkspaceTab, type AppView } from './appRouting'

type HelpTarget = { guide: 'user-guide' | 'admin-guide' | 'general'; article: string; section?: string }

const userGuide = (article: string, section?: string): HelpTarget => ({ guide: 'user-guide', article, section })
const adminGuide = (article: string, section?: string): HelpTarget => ({ guide: 'admin-guide', article, section })
const generalGuide = (article: string, section?: string): HelpTarget => ({ guide: 'general', article, section })

const SETTINGS_HELP_BY_ID: Record<string, HelpTarget> = Object.assign(
  Object.create(null) as Record<string, HelpTarget>,
  {
    clusters: adminGuide('clusters'),
    controllers: adminGuide('platform', 'multi-controller-horizontal-scale-out'),
    database: adminGuide('data-model'),
    analysis: userGuide('root-cause'),
    'prometheus-capture': userGuide('prometheus-monitoring'),
    'dynatrace-capture': userGuide('dynatrace-monitoring'),
    'elk-capture': userGuide('elastic-monitoring'),
    github: generalGuide('github'),
    'ai-agent': userGuide('ai-workflows'),
    'admin-support': adminGuide('administration', 'admin-support-channel'),
    powerbi: userGuide('powerbi'),
    confluence: userGuide('powerbi', 'confluence-data-center-and-cloud-result-publishing'),
  },
)

// Every sidebar destination links to the help section that covers it, not just
// a loosely related article. The Help pages themselves have none.
const PAGE_HELP: Partial<Record<AppView['page'], HelpTarget>> = {
  dashboard: userGuide('orientation', 'the-dashboard'),
  activity: userGuide('object-activity'),
  'new-test': userGuide('execution', 'launching-a-test'),
  tests: userGuide('scenarios'),
  'command-center': userGuide('execution', 'monitoring-a-live-run'),
  test: userGuide('execution', 'monitoring-a-live-run'),
  monitoring: userGuide('execution', 'monitoring-a-live-run'),
  fleet: userGuide('execution', 'monitoring-a-live-run'),
  schedules: userGuide('execution', 'scheduling-recurring-runs'),
  results: userGuide('results'),
  report: userGuide('results'),
  'recorder-panel': userGuide('replay', 'recording-and-correlation'),
  repository: userGuide('shared-assets', 'repository-and-shared-assets'),
  'shared-assets': userGuide('shared-assets', 'repository-and-shared-assets'),
  settings: userGuide('shared-assets', 'settings-reference'),
  access: adminGuide('administration', 'the-access-console'),
}

function helpTarget(view: AppView, scriptsSubView?: string): HelpTarget | undefined {
  if (view.page === 'scripts') {
    if (view.mode === 'record' || scriptsSubView === 'recorder') return userGuide('replay', 'recording-and-correlation')
    // Importers opened from script builder keep mode=create in the URL; the
    // open sub-view says which help applies.
    return userGuide(view.mode === 'import' || scriptsSubView?.endsWith('import') ? 'imports' : 'authoring')
  }
  if (view.page === 'tests' && view.scenarioView === 'plans') return userGuide('execution', 'chaining-runs-with-execution-plans')
  if (view.page === 'tests' && (view.scenarioView === 'builder' || view.scenarioView === 'inspect')) return userGuide('scenarios', 'building-a-scenario')
  if (view.page === 'test' && isArchiveTestWorkspaceTab(view.tab)) return userGuide('results')
  // Test data on its live tables, or opened on one (table ids carry this prefix).
  if (view.page === 'shared-assets' && (view.section ?? 'test-data') === 'test-data' && (view.kind === 'live' || view.resourceId?.startsWith('project-table-'))) return userGuide('project-live-tables')
  // A report's Where time goes section leads with the root-cause panel.
  if (view.page === 'report' && view.section === 'time') return userGuide('root-cause')
  if (view.page === 'report' && view.section === 'browser') return userGuide('browser-intelligence', 'the-browser-area-of-a-run-report')
  if (view.page === 'monitoring' && view.category === 'telemetry') return userGuide('monitoring-governance')
  if (view.page === 'settings' && view.setting && SETTINGS_HELP_BY_ID[view.setting]) return SETTINGS_HELP_BY_ID[view.setting]
  return PAGE_HELP[view.page]
}

export function contextualHelpHash(view: AppView, scriptsSubView?: string): string | undefined {
  const help = helpTarget(view, scriptsSubView)
  if (!help) return undefined
  const params = new URLSearchParams({ guide: help.guide, article: help.article })
  if (help.section) params.set('section', help.section)
  return `#/docs?${params}`
}
