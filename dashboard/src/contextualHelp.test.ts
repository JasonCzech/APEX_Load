import { expect, it } from 'vitest'
import { contextualHelpHash } from './contextualHelp'
import { articleForSection, helpArticles, loadHelpSource } from './helpContent'
import type { AppView } from './appRouting'

const cases: [AppView, string, string, string?][] = [
  [{ page: 'dashboard' }, 'user-guide', 'orientation', 'the-dashboard'], [{ page: 'activity' }, 'user-guide', 'object-activity'],
  [{ page: 'scripts' }, 'user-guide', 'authoring'], [{ page: 'scripts', mode: 'import' }, 'user-guide', 'imports'],
  [{ page: 'scripts', mode: 'record' }, 'user-guide', 'replay', 'recording-and-correlation'],
  [{ page: 'scripts', mode: 'record', method: 'browser' }, 'user-guide', 'replay', 'recording-and-correlation'],
  [{ page: 'scripts', mode: 'record', method: 'proxy', session: 's1' }, 'user-guide', 'replay', 'recording-and-correlation'],
  [{ page: 'scripts', mode: 'record', method: 'device', session: 's1' }, 'user-guide', 'replay', 'recording-and-correlation'],
  [{ page: 'recorder-panel', sessionId: 's1' }, 'user-guide', 'replay', 'recording-and-correlation'],
  [{ page: 'tests' }, 'user-guide', 'scenarios'],
  [{ page: 'tests', scenarioView: 'plans' }, 'user-guide', 'execution', 'chaining-runs-with-execution-plans'],
  [{ page: 'new-test' }, 'user-guide', 'execution', 'launching-a-test'],
  [{ page: 'command-center' }, 'user-guide', 'execution', 'monitoring-a-live-run'], [{ page: 'test', testId: 'run' }, 'user-guide', 'execution', 'monitoring-a-live-run'],
  [{ page: 'test', testId: 'run', tab: 'archive' }, 'user-guide', 'results'],
  [{ page: 'monitoring' }, 'user-guide', 'execution', 'monitoring-a-live-run'],
  [{ page: 'monitoring', category: 'telemetry' }, 'user-guide', 'monitoring-governance'],
  [{ page: 'fleet' }, 'user-guide', 'execution', 'monitoring-a-live-run'], [{ page: 'schedules' }, 'user-guide', 'execution', 'scheduling-recurring-runs'],
  [{ page: 'results' }, 'user-guide', 'results'], [{ page: 'report', testId: 'run' }, 'user-guide', 'results'],
  [{ page: 'report', testId: 'run', section: 'browser' }, 'user-guide', 'browser-intelligence', 'the-browser-area-of-a-run-report'],
  [{ page: 'repository' }, 'user-guide', 'shared-assets', 'repository-and-shared-assets'], [{ page: 'settings' }, 'user-guide', 'shared-assets', 'settings-reference'],
  [{ page: 'shared-assets', section: 'test-data', kind: 'live' }, 'user-guide', 'project-live-tables'],
  [{ page: 'shared-assets', resourceId: 'project-table-1' }, 'user-guide', 'project-live-tables'],
  [{ page: 'settings', setting: 'clusters' }, 'admin-guide', 'clusters'],
  [{ page: 'settings', setting: 'database' }, 'admin-guide', 'data-model'],
  [{ page: 'settings', setting: 'prometheus-capture' }, 'user-guide', 'prometheus-monitoring'],
  [{ page: 'settings', setting: 'dynatrace-capture' }, 'user-guide', 'dynatrace-monitoring'],
  [{ page: 'settings', setting: 'elk-capture' }, 'user-guide', 'elastic-monitoring'],
  [{ page: 'settings', setting: 'github' }, 'general', 'github'],
  [{ page: 'settings', setting: 'ai-agent' }, 'user-guide', 'ai-workflows'],
  [{ page: 'settings', setting: 'admin-support' }, 'admin-guide', 'administration', 'admin-support-channel'],
  [{ page: 'settings', setting: 'powerbi' }, 'user-guide', 'powerbi'],
  [{ page: 'settings', setting: 'confluence' }, 'user-guide', 'powerbi', 'confluence-data-center-and-cloud-result-publishing'],
  [{ page: 'report', testId: 'run', section: 'time' }, 'user-guide', 'root-cause'], [{ page: 'settings', setting: 'analysis' }, 'user-guide', 'root-cause'],
  [{ page: 'access' }, 'admin-guide', 'administration', 'the-access-console'],
]

it('links every sidebar destination to the help section that covers it', async () => {
  for (const [view, guide, id, section] of cases) {
    expect(contextualHelpHash(view), view.page).toBe(`#/docs?guide=${guide}&article=${id}${section ? `&section=${section}` : ''}`)
    const article = helpArticles.find(candidate => candidate.id === id && candidate.area === guide)
    expect(article, `${guide}/${id}`).toBeDefined()
    // The section must exist in the bundled article, or the link lands on "not available".
    if (section) expect(articleForSection(article!.path, section, await loadHelpSource(article!)), `${id}#${section}`).toBeDefined()
  }
})

it('sends an importer opened from script builder to the import help', () => {
  expect(contextualHelpHash({ page: 'scripts', mode: 'create' }, 'jmeter-import')).toBe('#/docs?guide=user-guide&article=imports')
  expect(contextualHelpHash({ page: 'scripts', mode: 'create' }, 'create')).toBe('#/docs?guide=user-guide&article=authoring')
  // What scripts share has its own page and help.
  expect(contextualHelpHash({ page: 'shared-assets', section: 'secrets' })).toBe('#/docs?guide=user-guide&article=shared-assets&section=repository-and-shared-assets')
})

it('offers no page help link on the help pages themselves and ignores Object.prototype keys', () => {
  expect(contextualHelpHash({ page: 'docs' })).toBeUndefined()
  expect(contextualHelpHash({ page: 'swagger' })).toBeUndefined()
  expect(contextualHelpHash({ page: 'settings', setting: 'toString' })).toBe('#/docs?guide=user-guide&article=shared-assets&section=settings-reference')
  expect(contextualHelpHash({ page: 'settings', setting: 'constructor' })).toBe('#/docs?guide=user-guide&article=shared-assets&section=settings-reference')
})

it('routes Scenario builder to Building A Scenario and Execution plans to chaining-runs help', () => {
  expect(contextualHelpHash({ page: 'tests', scenarioView: 'builder' })).toBe('#/docs?guide=user-guide&article=scenarios&section=building-a-scenario')
  expect(contextualHelpHash({ page: 'tests', scenarioView: 'inspect', scenarioId: 'sc-1' })).toBe('#/docs?guide=user-guide&article=scenarios&section=building-a-scenario')
  expect(contextualHelpHash({ page: 'tests', scenarioView: 'plans' })).toBe('#/docs?guide=user-guide&article=execution&section=chaining-runs-with-execution-plans')
})
