import './RolesAndPermissionsPanel.css'
import { useId, useMemo } from 'react'
import type {
  ApplicationRepository,
  DashboardAuthAccessOperation,
  DashboardAuthAccessResource,
  DashboardAuthEffectiveAccessResource,
  DashboardAuthRoleDefinition,
  DashboardAuthStatus,
  DashboardServiceAccount,
  DashboardSystemSettings,
  Domain,
  Project,
} from '../types'
import { accessHref } from './accessDestinations'
import {
  formatAuthRoleList,
  formatAuthStatusSummary,
  formatGrantSource,
  formatProjectRoleAssignments,
  formatRoleScope,
} from './settingsPageFormatters'
import { destinationTitle } from './settingsNavigation'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import RolePermissionsSimulator from './RolePermissionsSimulator'

export interface RolesAndPermissionsPanelProps {
  authMode?: DashboardSystemSettings['auth']['mode']
  authStatus?: DashboardAuthStatus
  authRoles: DashboardAuthRoleDefinition[]
  authAccessResources: DashboardAuthAccessResource[]
  policyLoading?: boolean
  policyError?: string
  onRetryPolicy?: () => void
  effectiveAuthAccessResources: DashboardAuthEffectiveAccessResource[]
  projects: Project[]
  domains: Domain[]
  applicationRepository?: ApplicationRepository | null
  activeDomain?: Domain | null
  activeProject?: Project | null
  canSimulatePrincipals: boolean
  canManageServiceAccounts: boolean
  serviceAccounts?: DashboardServiceAccount[]
  currentHash?: string
  active?: boolean
  onOpenServiceAccounts?: () => void
}

const ROLE_DISPLAY_ORDER = ['viewer', 'editor', 'ci_runner', 'project_admin', 'system_admin'] as const

const FALLBACK_ROLES: readonly DashboardAuthRoleDefinition[] = [
  { id: 'viewer', name: 'Viewer', scope: 'global_or_project', description: 'Read-only access to dashboards, archives, and project-scoped monitoring.' },
  { id: 'editor', name: 'Editor', scope: 'global_or_project', description: 'Create and modify scripts, scenarios, and runs without governance controls.' },
  { id: 'ci_runner', name: 'CI Runner', scope: 'project', description: 'Least-privilege identity for policy-controlled CI execution and result reads.' },
  { id: 'project_admin', name: 'Project Admin', scope: 'global_or_project', description: 'Govern a project’s assets, quotas, and execution lifecycle.' },
  { id: 'system_admin', name: 'System Admin', scope: 'global', description: 'Full platform administration across settings, domains, projects, and identity.' },
]

function orderRoles(roles: DashboardAuthRoleDefinition[]): DashboardAuthRoleDefinition[] {
  const source = roles.length > 0 ? roles : [...FALLBACK_ROLES]
  const rank = new Map<string, number>(ROLE_DISPLAY_ORDER.map((id, index) => [id, index]))
  return [...source].sort((left, right) => {
    const leftRank = rank.get(left.id) ?? ROLE_DISPLAY_ORDER.length
    const rightRank = rank.get(right.id) ?? ROLE_DISPLAY_ORDER.length
    if (leftRank !== rightRank) return leftRank - rightRank
    return left.name.localeCompare(right.name)
  })
}

function grantedScopesForRole(operation: DashboardAuthAccessOperation, roleId: string): string[] {
  const scopes: string[] = []
  if (operation.global_roles?.includes(roleId)) scopes.push('Global')
  if (operation.domain_roles?.includes(roleId)) scopes.push('Domain')
  if (operation.project_roles?.includes(roleId)) scopes.push('Project')
  if (operation.application_repository_roles?.includes(roleId)) scopes.push('Repository')
  return scopes
}

export default function RolesAndPermissionsPanel({
  authMode,
  authStatus,
  authRoles,
  authAccessResources,
  policyLoading = false,
  policyError = '',
  onRetryPolicy,
  effectiveAuthAccessResources,
  projects,
  domains,
  applicationRepository,
  activeDomain,
  activeProject,
  canSimulatePrincipals,
  canManageServiceAccounts,
  serviceAccounts,
  currentHash,
  active = true,
  onOpenServiceAccounts,
}: RolesAndPermissionsPanelProps) {
  const roleMatrixCaptionId = useId()
  const sessionMatrixCaptionId = useId()
  const orderedRoles = useMemo(() => orderRoles(authRoles), [authRoles])
  const domainNames = useMemo(
    () => new Map(domains.map(domain => [domain.id, domain.name] as const)),
    [domains],
  )
  const projectNames = useMemo(
    () => new Map(projects.map(project => [project.id, project.name] as const)),
    [projects],
  )
  const repositoryNames = useMemo(
    () => (applicationRepository ? new Map([[applicationRepository.id, applicationRepository.name] as const]) : undefined),
    [applicationRepository],
  )
  const bypassActive = authMode === 'dev' || authMode === 'disabled'

  return (
    <div className="roles-matrix-panel" data-setting-field="access.governance.roles">
      <div className="settings-subsection">
        <div className="settings-manager-summary">
          <div className="setting-info">
            <h4 data-access-roles-heading="true" tabIndex={-1} className="setting-label">
              {destinationTitle('roles')}
            </h4>
            <span className="setting-desc">
              Controller RBAC role matrix, current session effective access, and principal permission preview across workspaces.
            </span>
          </div>
          <div className="roles-matrix-header-actions">
            {canManageServiceAccounts ? (
              onOpenServiceAccounts ? (
                <button
                  className="btn btn-secondary btn-sm"
                  type="button"
                  data-setting-field="access.governance.roles"
                  onClick={onOpenServiceAccounts}
                >
                  Manage service accounts
                </button>
              ) : (
                <a
                  className="btn btn-secondary btn-sm"
                  data-setting-field="access.governance.roles"
                  href={accessHref('accounts', currentHash)}
                >
                  Manage service accounts
                </a>
              )
            ) : (
              <span className="setting-desc">Service-account API keys require key-management access.</span>
            )}
          </div>
        </div>

        {bypassActive && (
          <div className="settings-notice" role="status">
            Development bypass is active: local requests bypass authentication, while the built-in role matrix, current session summary, and role permissions preview remain available below.
          </div>
        )}
      </div>

      <div className="settings-subsection">
        <div className="settings-manager-summary">
          <div className="setting-info">
            <span className="setting-label">Built-in role matrix</span>
            <span className="setting-desc">
              APEX Load applies these roles through the controller RBAC matrix across OIDC, trusted-header, local login, and service-account requests.
            </span>
          </div>
          <strong>
            {policyLoading && authAccessResources.length === 0
              ? 'Loading…'
              : policyError && authAccessResources.length === 0
                ? 'Unavailable'
                : `${orderedRoles.length} roles · ${authAccessResources.length} resources`}
          </strong>
        </div>

        {authAccessResources.length > 0 ? (
          <div className="roles-matrix-table-wrap" tabIndex={0} role="region" aria-labelledby={roleMatrixCaptionId}>
            <table className="roles-matrix-table">
              <caption id={roleMatrixCaptionId} className="sr-only">Built-in role matrix</caption>
              <thead>
                <tr>
                  <th scope="col">Resource &amp; operation</th>
                  {orderedRoles.map(role => (
                    <th key={role.id} scope="col">{role.name}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                <tr>
                  <th scope="row">Binding scopes</th>
                  {orderedRoles.map(role => (
                    <td key={role.id}>{formatRoleScope(role.scope)}</td>
                  ))}
                </tr>
                <tr>
                  <th scope="row">Role summary</th>
                  {orderedRoles.map(role => (
                    <td key={role.id}>
                      <div>{role.description}</div>
                      {role.capabilities && role.capabilities.length > 0 && (
                        <div className="roles-matrix-capabilities">{role.capabilities.join(' · ')}</div>
                      )}
                    </td>
                  ))}
                </tr>
                {authAccessResources.map(resource => (
                  <FragmentGroup key={resource.id} resource={resource} roles={orderedRoles} />
                ))}
              </tbody>
            </table>
          </div>
        ) : policyLoading ? (
          <LoadingState inline what="RBAC policy matrix" />
        ) : policyError ? (
          <div className="settings-inline-actions" role="alert">
            <span className="settings-error-inline">{policyError}</span>
            {onRetryPolicy && (
              <button type="button" className="btn btn-secondary btn-sm" onClick={onRetryPolicy}>
                Retry policy matrix
              </button>
            )}
          </div>
        ) : (
          <EmptyState compact title="No RBAC policy resources available." />
        )}
      </div>

      <div className="settings-subsection">
        <div className="settings-manager-summary">
          <div className="setting-info">
            <span className="setting-label">Current session effective access</span>
            <span className="setting-desc">
              Evaluates the active session identity against {activeProject?.name || 'Global'} and the controller RBAC matrix.
            </span>
          </div>
          <strong>{activeProject?.name || 'Global'}</strong>
        </div>

        <dl className="roles-matrix-session-summary">
          <div>
            <dt>Authentication status</dt>
            <dd>{formatAuthStatusSummary(authStatus)}</dd>
          </div>
          {authStatus?.authenticated && authStatus.user ? (
            <>
              <div>
                <dt>Subject</dt>
                <dd className="cell-mono">{authStatus.user.subject}</dd>
              </div>
              <div>
                <dt>Display name</dt>
                <dd>{authStatus.user.display_name || 'Not provided'}</dd>
              </div>
              <div>
                <dt>Email</dt>
                <dd>{authStatus.user.email || 'Not provided'}</dd>
              </div>
              <div>
                <dt>Global roles</dt>
                <dd>{formatAuthRoleList(authStatus.user.global_roles)}</dd>
              </div>
              {Object.keys(authStatus.user.domain_roles || {}).length > 0 && (
                <div>
                  <dt>Domain role assignments</dt>
                  <dd>{formatProjectRoleAssignments(authStatus.user.domain_roles, domainNames)}</dd>
                </div>
              )}
              <div>
                <dt>Project role assignments</dt>
                <dd>{formatProjectRoleAssignments(authStatus.user.project_roles, projectNames)}</dd>
              </div>
              {Object.keys(authStatus.user.application_repository_roles || {}).length > 0 && (
                <div>
                  <dt>Application repository role assignments</dt>
                  <dd>{formatProjectRoleAssignments(authStatus.user.application_repository_roles, repositoryNames)}</dd>
                </div>
              )}
            </>
          ) : !bypassActive ? (
            <div>
              <dt>Identity</dt>
              <dd>No authenticated user detected</dd>
            </div>
          ) : null}
        </dl>

        {effectiveAuthAccessResources.length > 0 && (
          <div className="roles-matrix-table-wrap" tabIndex={0} role="region" aria-labelledby={sessionMatrixCaptionId}>
            <table className="roles-matrix-table">
              <caption id={sessionMatrixCaptionId} className="sr-only">Current session effective access</caption>
              <thead>
                <tr>
                  <th scope="col">Resource</th>
                  <th scope="col">Operation</th>
                  <th scope="col">Access</th>
                  <th scope="col">Grant source</th>
                </tr>
              </thead>
              <tbody>
                {effectiveAuthAccessResources.flatMap(resource =>
                  resource.operations.map((operation, index) => (
                    <tr key={`${resource.id}:${operation.id}`}>
                      <td>{index === 0 ? resource.name : ''}</td>
                      <td>{operation.label}</td>
                      <td>
                        <span className={`roles-matrix-badge ${operation.allowed ? 'allowed' : 'denied'}`}>
                          {operation.allowed ? 'Allowed' : 'Denied'}
                        </span>
                      </td>
                      <td>{formatGrantSource(operation.grant_source)}{operation.grant_source_details?.length ? <p>{operation.grant_source_details.join(' · ')}</p> : null}</td>
                    </tr>
                  )),
                )}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <RolePermissionsSimulator
        projects={projects}
        domains={domains}
        applicationRepository={applicationRepository}
        activeDomain={activeDomain}
        activeProject={activeProject}
        canSimulatePrincipals={canSimulatePrincipals}
        canManageServiceAccounts={canManageServiceAccounts}
        serviceAccounts={serviceAccounts}
        active={active}
      />
    </div>
  )
}

function FragmentGroup({
  resource,
  roles,
}: {
  resource: DashboardAuthAccessResource
  roles: DashboardAuthRoleDefinition[]
}) {
  return (
    <>
      <tr>
        <th scope="colgroup" colSpan={roles.length + 1} className="roles-matrix-group-header">
          <strong>{resource.name}</strong>
          <span>{resource.description}</span>
        </th>
      </tr>
      {resource.operations.map(operation => (
        <tr key={`${resource.id}:${operation.id}`}>
          <th scope="row" className="roles-matrix-operation-cell">{operation.label}</th>
          {roles.map(role => {
            const scopes = grantedScopesForRole(operation, role.id)
            return (
              <td key={role.id} className={scopes.length > 0 ? 'roles-matrix-cell-grant' : 'roles-matrix-cell-deny'}>
                {scopes.length > 0 ? (
                  <span className="roles-matrix-grant">
                    <span aria-hidden="true">✓</span>
                    <span>{scopes.join(', ')}</span>
                  </span>
                ) : (
                  <span className="roles-matrix-deny">
                    <span aria-hidden="true">—</span>
                    <span className="sr-only">Not granted</span>
                  </span>
                )}
              </td>
            )
          })}
        </tr>
      ))}
    </>
  )
}
