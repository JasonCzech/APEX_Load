import './Access.css'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useApi } from '../hooks/useApi'
import type {
  ApplicationRepository,
  DashboardAuthEffectiveAccess,
  DashboardServiceAccount,
  DashboardUser,
  Domain,
  Project,
} from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { formatGrantSource } from './settingsPageFormatters'
import LoadingState from './ux/LoadingState'

export interface RolePermissionsSimulatorProps {
  projects: Project[]
  domains: Domain[]
  applicationRepository?: ApplicationRepository | null
  activeDomain?: Domain | null
  activeProject?: Project | null
  canSimulatePrincipals: boolean
  canManageServiceAccounts: boolean
  serviceAccounts?: DashboardServiceAccount[]
  /** Delays directory loading until the Roles view is active/visible. */
  active?: boolean
}

export default function RolePermissionsSimulator({
  projects,
  domains,
  applicationRepository,
  activeDomain,
  activeProject,
  canSimulatePrincipals,
  canManageServiceAccounts,
  serviceAccounts,
  active = true,
}: RolePermissionsSimulatorProps) {
  const api = useApi()
  const resultCaptionId = useId()
  const [principal, setPrincipal] = useState<{ type: 'user' | 'service_account'; id: string }>({
    type: 'user',
    id: '',
  })
  const [users, setUsers] = useState<DashboardUser[]>([])
  const [loadedAccounts, setLoadedAccounts] = useState<DashboardServiceAccount[]>([])
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(0)
  const [hasMore, setHasMore] = useState(false)
  const [directoryLoading, setDirectoryLoading] = useState(false)
  const [directoryError, setDirectoryError] = useState('')
  const [directoryRevision, setDirectoryRevision] = useState(0)
  const [result, setResult] = useState<DashboardAuthEffectiveAccess | null>(null)
  const [errorMessage, setErrorMessage] = useState('')
  const [loading, setLoading] = useState(false)
  const generationRef = useRef(0)

  const resolvedAccounts = serviceAccounts ?? loadedAccounts
  const scopeKey = [
    principal.type,
    principal.id,
    activeProject?.id || '',
    activeProject?.domain_id || activeDomain?.id || '',
    applicationRepository?.id || '',
  ].join('\u0000')
  const scopeKeyRef = useRef(scopeKey)
  scopeKeyRef.current = scopeKey

  useEffect(() => {
    generationRef.current += 1
    setResult(null)
    setErrorMessage('')
    setLoading(false)
  }, [scopeKey])

  useEffect(() => {
    if (!canManageServiceAccounts && principal.type === 'service_account') {
      setPrincipal({ type: 'user', id: '' })
    }
  }, [canManageServiceAccounts, principal.type])

  useEffect(() => {
    if (!active || !canSimulatePrincipals || principal.type !== 'user') {
      if (principal.type === 'user') {
        setDirectoryLoading(false)
        setDirectoryError('')
      }
      return
    }
    if (typeof api.listAuthUsers !== 'function') {
      setDirectoryLoading(false)
      setDirectoryError('')
      return
    }
    let cancelled = false
    setDirectoryLoading(true)
    setDirectoryError('')
    setUsers([])
    void api.listAuthUsers({ q: query.trim() || undefined, limit: 50, offset: page * 50 })
      .then(response => {
        if (cancelled) return
        setUsers(response.users || [])
        setHasMore(response.has_more ?? (response.users || []).length === 50)
      })
      .catch(error => {
        if (!cancelled) setDirectoryError(getErrorMessage(error, 'Unable to search users'))
      })
      .finally(() => {
        if (!cancelled) setDirectoryLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [active, api, canSimulatePrincipals, directoryRevision, page, principal.type, query])

  useEffect(() => {
    if (!active || !canSimulatePrincipals || !canManageServiceAccounts || principal.type !== 'service_account') {
      if (principal.type === 'service_account') {
        setDirectoryLoading(false)
        setDirectoryError('')
      }
      return
    }
    if (serviceAccounts !== undefined || typeof api.listAuthServiceAccounts !== 'function') {
      setDirectoryLoading(false)
      setDirectoryError('')
      return
    }
    let cancelled = false
    setDirectoryLoading(true)
    setDirectoryError('')
    void api.listAuthServiceAccounts()
      .then(response => {
        if (!cancelled) setLoadedAccounts(response.service_accounts || [])
      })
      .catch(error => {
        if (!cancelled) setDirectoryError(getErrorMessage(error, 'Unable to load service accounts'))
      })
      .finally(() => {
        if (!cancelled) setDirectoryLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [active, api, canManageServiceAccounts, canSimulatePrincipals, directoryRevision, principal.type, serviceAccounts])

  const principalOptions = useMemo(() => (
    principal.type === 'user'
      ? users.map(user => ({ id: user.id, label: user.display_name || user.subject }))
      : resolvedAccounts.map(account => ({ id: account.id, label: account.name }))
  ), [principal.type, resolvedAccounts, users])

  // Mirror the backend normalization (empty project_id -> "unassigned", empty domain_id -> "default")
  // so the displayed scope matches what the simulator evaluates.
  const projectLabel = activeProject?.name || projects.find(p => p.id === activeProject?.id)?.name || 'Unassigned'
  const domainLabel = domains.find(domain => domain.id === activeProject?.domain_id)?.name
    || activeDomain?.name
    || 'Default Domain'

  const runSimulator = async () => {
    if (!canSimulatePrincipals || typeof api.getAuthEffectiveAccessForPrincipal !== 'function') return
    const principalID = principal.id.trim()
    if (!principalID) {
      setErrorMessage('Choose a principal to simulate.')
      setResult(null)
      return
    }
    const requestGeneration = ++generationRef.current
    const requestedScopeKey = scopeKey
    const isCurrentRequest = () => (
      generationRef.current === requestGeneration
      && scopeKeyRef.current === requestedScopeKey
    )
    setLoading(true)
    setErrorMessage('')
    try {
      const response = await api.getAuthEffectiveAccessForPrincipal({
        principal_type: principal.type,
        principal_id: principalID,
        project_id: activeProject?.id,
        domain_id: activeProject?.domain_id || activeDomain?.id,
        application_repository_id: applicationRepository?.id,
      })
      if (isCurrentRequest()) setResult(response)
    } catch (error: unknown) {
      if (!isCurrentRequest()) return
      setErrorMessage(getErrorMessage(error, 'Unable to simulate effective access'))
      setResult(null)
    } finally {
      if (isCurrentRequest()) setLoading(false)
    }
  }

  return (
    <section className="access-simulator" data-setting-field="access.simulator.principal">
      <h4>Role permissions preview</h4>
      <p className="setting-desc">
        Preview assigned role permissions in the active scope (project {projectLabel}, domain {domainLabel}). This is not an API authorization check: account status, token scopes and route policies may deny these operations.
      </p>

      {!canSimulatePrincipals ? (
        <p className="setting-desc" role="status">
          Simulating another principal’s permissions requires system administrator access. Review Current session effective access above for your own permissions in this scope.
        </p>
      ) : (
        <>
          <form onSubmit={event => { event.preventDefault(); void runSimulator() }}>
            {principal.type === 'user' && (
              <div className="access-table-toolbar">
                <label>
                  <span>Find a user for role preview</span>
                  <input
                    name="simulator_user_query"
                    value={query}
                    autoCorrect="off"
                    autoCapitalize="none"
                    spellCheck={false}
                    onChange={event => {
                      setQuery(event.target.value)
                      setPage(0)
                      setPrincipal({ type: 'user', id: '' })
                      setResult(null)
                    }}
                  />
                </label>
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  disabled={directoryLoading || page === 0}
                  onClick={() => {
                    setPage(value => Math.max(0, value - 1))
                    setPrincipal({ type: 'user', id: '' })
                    setResult(null)
                  }}
                >
                  Previous users
                </button>
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  disabled={directoryLoading || !hasMore}
                  onClick={() => {
                    setPage(value => value + 1)
                    setPrincipal({ type: 'user', id: '' })
                    setResult(null)
                  }}
                >
                  More users
                </button>
              </div>
            )}

            {directoryLoading && (
              <LoadingState
                inline
                what={principal.type === 'user' ? 'user choices' : 'service-account choices'}
              />
            )}
            {directoryError && (
              <div className="settings-inline-actions" role="alert">
                <span className="settings-error-inline">{directoryError}</span>
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={() => setDirectoryRevision(value => value + 1)}
                >
                  {principal.type === 'user' ? 'Retry user search' : 'Retry service accounts'}
                </button>
              </div>
            )}

            <div className="access-form-grid">
              <label>
                <span>Principal type</span>
                <select
                  name="principal_type"
                  value={principal.type}
                  onChange={event => {
                    setPrincipal({ type: event.target.value as 'user' | 'service_account', id: '' })
                    setResult(null)
                    setErrorMessage('')
                    setDirectoryLoading(false)
                    setDirectoryError('')
                  }}
                >
                  <option value="user">User</option>
                  {canManageServiceAccounts && <option value="service_account">Service account</option>}
                </select>
              </label>
              <label>
                <span>Principal</span>
                <select
                  name="principal_id"
                  value={principal.id}
                  onChange={event => {
                    setPrincipal(prev => ({ ...prev, id: event.target.value }))
                    setResult(null)
                  }}
                >
                  <option value="">Select…</option>
                  {principalOptions.map(option => (
                    <option key={option.id} value={option.id}>{option.label}</option>
                  ))}
                </select>
              </label>
            </div>

            <div className="access-form-actions">
              <button className="btn btn-secondary btn-sm" type="submit" disabled={loading || !principal.id}>
                {loading ? 'Simulating…' : 'Simulate'}
              </button>
            </div>
          </form>

          {errorMessage && <div className="access-alert error" role="alert">{errorMessage}</div>}

          {result && (
            <div className="access-simulator-result">
              <p className="setting-desc">
                <strong>{result.principal_name || 'Principal'}</strong>
                {result.scopes_narrow_api_access ? ' — token scopes further narrow this key’s API access.' : ''}
              </p>
              <div className="access-table-wrap" tabIndex={0} role="region" aria-labelledby={resultCaptionId}>
                <table className="access-data-table access-review-table">
                  <caption id={resultCaptionId} className="sr-only">
                    Simulated role permissions for {result.principal_name || 'selected principal'}
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Resource</th>
                      <th scope="col">Operations granted by roles</th>
                    </tr>
                  </thead>
                  <tbody>
                    {result.resources.map(resource => {
                      const allowed = resource.operations.filter(op => op.allowed)
                      return (
                        <tr key={resource.id}>
                          <td>{resource.name}</td>
                          <td className={allowed.length === 0 ? 'access-muted' : ''}>
                            {allowed.length === 0 ? 'None' : (
                              <ul>
                                {allowed.map(operation => (
                                  <li key={operation.id}>
                                    {operation.label}
                                    {operation.grant_source && <p className="setting-desc">{formatGrantSource(operation.grant_source)}</p>}
                                    {operation.grant_source_details?.length ? <p className="setting-desc">{operation.grant_source_details.join(' · ')}</p> : null}
                                  </li>
                                ))}
                              </ul>
                            )}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </>
      )}
    </section>
  )
}
