import { viewToLocationHash } from '../appRouting'
import { WORKSPACE_SCOPE_PARAMS } from './helpRouteKey'

function sameProjectScope(projectId: string): { applicationId?: string; releaseId?: string } {
  if (typeof window === 'undefined') return {}
  const params = new URLSearchParams(window.location.hash.split('?')[1] || '')
  const currentProject = params.get(WORKSPACE_SCOPE_PARAMS[0])
  if (currentProject && currentProject !== projectId) return {}
  const applicationId = params.get(WORKSPACE_SCOPE_PARAMS[1]) || undefined
  const releaseId = params.get(WORKSPACE_SCOPE_PARAMS[2]) || undefined
  return {
    ...(applicationId ? { applicationId } : {}),
    ...(releaseId ? { releaseId } : {}),
  }
}

/** A scenario's builder at its Data step, where a binding is changed or removed. */
export function scenarioDataStepHref(scenarioId: string, projectId: string): string {
  return viewToLocationHash({ page: 'tests', scenarioView: 'builder', scenarioId, scenarioStep: 'data', projectId, ...sameProjectScope(projectId) })
}

/** The Scenario library, where an archived scenario is restored. */
export function scenarioLibraryHref(projectId: string): string {
  return viewToLocationHash({ page: 'tests', scenarioView: 'library', projectId, ...sameProjectScope(projectId) })
}

/** The script editor for a saved script; a target opens its data tab on that dataset or parameter. */
export function scriptEditorHref(scriptId: string, projectId: string, target?: { dataSource?: string; parameter?: string }): string {
  return viewToLocationHash({
    page: 'scripts', mode: 'edit', scriptId, projectId, ...sameProjectScope(projectId),
    ...(target?.dataSource || target?.parameter ? { scriptTab: 'parameter-data' } : {}),
    ...(target?.dataSource ? { scriptDataSource: target.dataSource } : {}),
    ...(target?.parameter ? { scriptParameter: target.parameter } : {}),
  })
}
