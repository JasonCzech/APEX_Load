import { appendTelemetryDiagnostic } from './components/monitoringTelemetryDiagnostics'
import { ApiError } from './hooks/apiClient'
import type { DashboardAuthStatus, Domain, Project, TelemetryDiagnosticEntry } from './types'

export function dashboardSnapshotAudience(
  authStatus: DashboardAuthStatus | undefined,
  devViewMode: string,
  activeProjectId?: string,
  activeDomainId?: string,
  activeApplicationRepositoryId?: string,
): 'admin' | 'user' {
  if (authStatus?.mode === 'dev') {
    return devViewMode === 'user' ? 'user' : 'admin'
  }
  if (!authStatus || !authStatus.enabled) {
    return 'admin'
  }

  const relevantRoles = [
    ...(authStatus.user?.global_roles || []),
    ...(activeDomainId ? authStatus.user?.domain_roles?.[activeDomainId] || [] : []),
    ...(activeApplicationRepositoryId
      ? authStatus.user?.application_repository_roles?.[activeApplicationRepositoryId] || []
      : []),
    ...(activeProjectId ? authStatus.user?.project_roles?.[activeProjectId] || [] : []),
  ]
  return relevantRoles.some(role => role === 'system_admin' || role === 'project_admin')
    ? 'admin'
    : 'user'
}

// The server returns sorted role sets. Ignore only grants on other projects.
export function scriptEditorAuthority(auth: DashboardAuthStatus | undefined, project: Project | null): string | undefined {
  const user = auth?.user
  if (!project || auth?.provider !== 'entra' || !auth.authenticated || !user?.subject) return undefined
  return JSON.stringify([
    user.subject, user.id, project.id, project.domain_id, user.global_roles,
    user.project_roles?.[project.id], user.domain_roles, user.application_repository_roles, user.scopes,
  ])
}

export function projectForActiveDomain(activeDomain: Domain | null, selectedProject: Project | null): Project | null {
  if (!activeDomain || !selectedProject) return null
  return (selectedProject.domain_id || 'default') === activeDomain.id ? selectedProject : null
}

export interface ApplicationCreateTarget {
  project: Project
  inDomain: boolean
}

/**
 * Resolve which project a new application belongs to. An explicit projectID
 * wins over the workspace project. A pinned project outside the active domain
 * is reported as out-of-domain so the caller can commit the create without
 * rescoping the view to a project the user can no longer see — a defensive
 * path: scope switches currently remount pages and clear drafts before a
 * cross-domain pin can exist.
 */
export function resolveApplicationCreateTarget(
  projects: Project[],
  domainProjects: Project[],
  activeProject: Project | null,
  requestedProjectID?: string,
): ApplicationCreateTarget | null {
  const project = requestedProjectID
    ? projects.find(candidate => candidate.id === requestedProjectID) || null
    : activeProject
  if (!project) return null
  return {
    project,
    inDomain: domainProjects.some(candidate => candidate.id === project.id),
  }
}

export function isCurrentRepositoryRequest(
  requestGeneration: number,
  requestDomainID: string,
  currentGeneration: number,
  currentDomainID: string,
): boolean {
  return requestGeneration === currentGeneration && requestDomainID === currentDomainID
}

export function isCurrentCatalogRequest(
  requestGeneration: number,
  currentGeneration: number,
): boolean {
  return requestGeneration === currentGeneration
}

export function isCurrentApplicationCreateScope(
  invocation: { projectId?: string; generation: number },
  current: { projectId?: string; generation: number },
): boolean {
  return invocation.generation === current.generation && invocation.projectId === current.projectId
}

export function isProjectScopedMessageCurrent(messageProjectID?: string, currentProjectID?: string): boolean {
  return !messageProjectID || messageProjectID === currentProjectID
}

export function appendProjectTelemetryDiagnostic(
  previous: Record<string, TelemetryDiagnosticEntry[]>,
  projectID: string,
  next: TelemetryDiagnosticEntry,
): Record<string, TelemetryDiagnosticEntry[]> {
  if (!projectID) return previous
  return {
    ...previous,
    [projectID]: appendTelemetryDiagnostic(previous[projectID] || [], next),
  }
}

export async function resolveScenarioDraftOwner(
  getScenarioDraft: (projectId: string, draftId: string, options?: { signal?: AbortSignal }) => Promise<{ project_id?: string }>,
  draftId: string,
  candidateProjectIds: string[],
  options?: { signal?: AbortSignal },
): Promise<{ project_id: string }> {
  const seen = new Set<string>()
  for (const rawProjectId of candidateProjectIds) {
    if (options?.signal?.aborted) {
      throw new DOMException('Aborted', 'AbortError')
    }
    const projectId = rawProjectId.trim()
    if (!projectId || seen.has(projectId)) continue
    seen.add(projectId)
    try {
      const draft = await getScenarioDraft(projectId, draftId, options?.signal ? { signal: options.signal } : undefined)
      return { project_id: draft.project_id?.trim() || projectId }
    } catch (error: unknown) {
      if (options?.signal?.aborted) {
        throw error
      }
      if (error instanceof ApiError && (error.status === 404 || error.status === 403)) {
        continue
      }
      throw error
    }
  }
  if (seen.size === 0) {
    throw new Error('no accessible projects are available to locate this scenario draft')
  }
  throw new Error('the scenario draft was not found in your accessible projects')
}

export function telemetryDiagnosticsForProject(
  diagnosticsByProject: Record<string, TelemetryDiagnosticEntry[]>,
  projectID?: string,
): TelemetryDiagnosticEntry[] {
  return projectID ? diagnosticsByProject[projectID] || [] : []
}
