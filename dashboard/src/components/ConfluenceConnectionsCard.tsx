import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import {
  useConfluenceApi,
  type ConfluenceAuthMode,
  type ConfluenceConnection,
  type ConfluenceConnectionInput,
  type ConfluenceDeploymentType,
} from '../hooks/api/useConfluenceApi'
import { useNavigationGuard } from '../hooks/NavigationGuardProvider'
import { getErrorMessage } from '../utils/errorUtils'
import './CaptureConnections.css'

const blank = (defaultDeployment: ConfluenceDeploymentType = 'cloud'): ConfluenceConnectionInput => ({
  name: '',
  enabled: false,
  deployment_type: defaultDeployment,
  site_url: '',
  auth_mode: defaultDeployment === 'data_center' ? 'bearer_pat' : 'basic',
  email: '',
  username: '',
  space_id: '',
  space_key: '',
  parent_page_id: '',
  token_secret_name: '',
  ca_pem: '',
  clear_custom_ca: false,
  approved_cidrs: undefined,
  auto_publish: false,
})

const fromSaved = (connection: ConfluenceConnection): ConfluenceConnectionInput => {
  const deployment: ConfluenceDeploymentType = connection.deployment_type === 'data_center' ? 'data_center' : 'cloud'
  const authMode: ConfluenceAuthMode = connection.auth_mode === 'bearer_pat' || (deployment === 'data_center' && !connection.auth_mode)
    ? (connection.auth_mode || 'bearer_pat')
    : 'basic'
  return {
    name: connection.name,
    enabled: connection.enabled,
    deployment_type: deployment,
    site_url: connection.site_url,
    auth_mode: authMode,
    email: connection.email || '',
    username: connection.username || '',
    space_id: connection.space_id || '',
    space_key: connection.space_key || '',
    parent_page_id: connection.parent_page_id || '',
    token_secret_name: '',
    ca_pem: '',
    clear_custom_ca: false,
    approved_cidrs: connection.approved_cidrs ? [...connection.approved_cidrs] : undefined,
    auto_publish: connection.auto_publish,
    updated_at: connection.updated_at,
  }
}

const canonicalEndpoint = (deployment: ConfluenceDeploymentType, rawUrl: string): string => {
  const trimmed = rawUrl.trim().replace(/\/+$/, '')
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    const host = parsed.hostname.toLowerCase()
    const port = parsed.port && parsed.port !== '443' ? `:${parsed.port}` : ''
    let path = parsed.pathname.replace(/\/+$/, '')
    if (deployment === 'cloud' && (path === '' || path === '/wiki')) path = ''
    return `${parsed.protocol}//${host}${port}${path}`
  } catch {
    return trimmed.toLowerCase()
  }
}

interface Props {
  projectId?: string
  canManage?: boolean
  canApprovePrivateNetworks?: boolean
  governanceKey?: string
}

export default function ConfluenceConnectionsCard(props: Props) {
  return <Editor key={props.projectId || 'none'} {...props} />
}

function Editor({ projectId, canManage = false, canApprovePrivateNetworks = false, governanceKey }: Props) {
  const api = useConfluenceApi()
  const [connections, setConnections] = useState<ConfluenceConnection[]>([])
  const [publicURL, setPublicURL] = useState(false)
  const [allowDataCenter, setAllowDataCenter] = useState(true)
  const [allowCloud, setAllowCloud] = useState(true)
  const [editing, setEditing] = useState<ConfluenceConnection | null>(null)
  const [draft, setDraft] = useState<ConfluenceConnectionInput>(() => blank())
  const [cidrDraft, setCidrDraft] = useState<string | null>(null)
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [deleting, setDeleting] = useState<string | null>(null)

  const automaticDestinationTaken = connections.some(connection => connection.auto_publish && connection.id !== editing?.id)

  const load = useCallback(async () => {
    if (!projectId) {
      setLoading(false)
      return
    }
    setLoading(true)
    try {
      const result = await api.listConfluenceConnections(projectId)
      setConnections(result.connections || [])
      setPublicURL(result.public_url_configured)
      setAllowDataCenter(result.allow_data_center ?? true)
      setAllowCloud(result.allow_cloud ?? true)
      setError('')
    } catch (cause) {
      setError(getErrorMessage(cause, 'Failed to load Confluence connections'))
    } finally {
      setLoading(false)
    }
  }, [api, projectId])

  useEffect(() => {
    void governanceKey
    void load()
  }, [load, governanceKey])

  const reset = () => {
    setEditing(null)
    setDraft(blank())
    setCidrDraft(null)
    setOpen(false)
  }

  const save = async () => {
    if (!projectId || busy) return false
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const isDC = draft.deployment_type === 'data_center'
      const payload: ConfluenceConnectionInput = {
        ...draft,
        deployment_type: isDC ? 'data_center' : 'cloud',
        auth_mode: isDC ? (draft.auth_mode || 'bearer_pat') : 'basic',
        token_secret_name: draft.token_secret_name?.trim() || undefined,
        ca_pem: draft.ca_pem?.trim() || undefined,
        clear_custom_ca: draft.clear_custom_ca || undefined,
        approved_cidrs: canApprovePrivateNetworks && draft.approved_cidrs !== undefined ? draft.approved_cidrs : undefined,
      }
      if (editing) await api.updateConfluenceConnection(projectId, editing.id, payload)
      else await api.createConfluenceConnection(projectId, payload)
      reset()
      await load()
      setNotice('Connection saved. Test the saved destination before publishing.')
      return true
    } catch (cause) {
      setError(getErrorMessage(cause, 'Failed to save Confluence connection'))
      return false
    } finally {
      setBusy(false)
    }
  }

  const baselineDraft = editing ? fromSaved(editing) : blank(allowCloud ? 'cloud' : 'data_center')
  const dirty = open && JSON.stringify(draft) !== JSON.stringify(baselineDraft)
  const dirtyRef = useRef(dirty)
  dirtyRef.current = dirty
  const saveRef = useRef(save)
  saveRef.current = save
  const resetRef = useRef(reset)
  resetRef.current = reset
  const guard = useMemo(
    () => ({
      id: 'confluence-connection-draft',
      label: 'Confluence connection draft',
      isDirty: () => dirtyRef.current,
      save: () => saveRef.current(),
      discard: () => resetRef.current(),
    }),
    [],
  )
  useNavigationGuard(guard, dirty)

  if (!projectId) return <p>Select a project to configure Confluence publishing.</p>

  const isDataCenter = draft.deployment_type === 'data_center'
  const effectiveAuthMode: ConfluenceAuthMode = isDataCenter ? (draft.auth_mode || 'bearer_pat') : 'basic'
  const editingDeployment: ConfluenceDeploymentType = editing?.deployment_type === 'data_center' ? 'data_center' : 'cloud'
  const editingAuthMode: ConfluenceAuthMode = editing?.auth_mode === 'bearer_pat' || (editingDeployment === 'data_center' && !editing?.auth_mode)
    ? (editing?.auth_mode || 'bearer_pat')
    : 'basic'
  const canRetainSavedToken = Boolean(
    editing?.has_token &&
    (draft.deployment_type || 'cloud') === editingDeployment &&
    effectiveAuthMode === editingAuthMode &&
    canonicalEndpoint(draft.deployment_type || 'cloud', draft.site_url) === canonicalEndpoint(editingDeployment, editing.site_url) &&
    ((draft.deployment_type || 'cloud') === 'cloud'
      ? draft.email.trim().toLowerCase() === (editing.email || '').trim().toLowerCase()
      : effectiveAuthMode === 'bearer_pat' || (draft.username || '').trim() === (editing.username || '').trim()) &&
    !draft.ca_pem?.trim() &&
    !draft.clear_custom_ca &&
    JSON.stringify(draft.approved_cidrs ?? []) === JSON.stringify(editing.approved_cidrs ?? []),
  )
  const bothDeploymentsDisabled = !allowCloud && !allowDataCenter
  const missingEnabledRequired = draft.enabled && (
    !draft.site_url.trim() ||
    !draft.parent_page_id.trim() ||
    (!draft.token_secret_name?.trim() && !canRetainSavedToken) ||
    (isDataCenter
      ? (!draft.space_key?.trim() || (effectiveAuthMode === 'basic' && !draft.username?.trim()))
      : (!draft.email.trim() || !draft.space_id.trim()))
  )

  return (
    <div className="capture-connections" aria-label="Confluence connections">
      <p>
        Publish run summaries and report charts to Atlassian Confluence Data Center (8.5 LTS+) or Confluence Cloud beneath a selected parent page.
        Automatic publishing is optional and applies to every archived run in this project.
      </p>
      {notice && <p role="status">{notice}</p>}
      {loading && <p role="status">Loading connections…</p>}
      {error && <p role="alert" className="form-error">{error}</p>}
      {error && <button type="button" className="btn btn-secondary" onClick={() => void load()}>Retry loading connections</button>}
      {!loading && !error && connections.length === 0 && <p>No Confluence connections are configured for this project.</p>}

      {connections.map(connection => {
        const isDCConn = connection.deployment_type === 'data_center'
        const deploymentBadge = isDCConn ? 'Data Center' : 'Cloud'
        const authLabel = isDCConn ? (connection.auth_mode === 'basic' ? 'Basic Auth' : 'PAT Bearer') : 'API Token'
        return (
          <div className="capture-connection-row" key={connection.id}>
            <div>
              <strong>{connection.name}</strong>
              <p>
                {deploymentBadge} ({authLabel}) · {connection.site_url ? `${connection.site_url} · ` : ''}
                {connection.status}
                {connection.auto_publish ? ' · Automatic publishing' : ''}
              </p>
              {connection.last_check_status && (
                <p>
                  Last test: {connection.last_check_status}
                  {connection.last_check_message ? ` — ${connection.last_check_message}` : ''}
                </p>
              )}
            </div>
            {canManage && (
              <div className="capture-actions">
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  disabled={busy || open}
                  onClick={() => {
                    setEditing(connection)
                    setDraft(fromSaved(connection))
                    setCidrDraft(null)
                    setOpen(true)
                  }}
                >
                  Edit
                </button>
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  disabled={busy || open || !connection.has_token}
                  onClick={async () => {
                    setBusy(true)
                    try {
                      await api.testConfluenceConnection(projectId, connection.id)
                      await load()
                      setNotice('Confluence destination verified.')
                    } catch (cause) {
                      await load()
                      setError(getErrorMessage(cause, 'Connection test failed'))
                    } finally {
                      setBusy(false)
                    }
                  }}
                >
                  Test saved connection
                </button>
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  disabled={busy || open}
                  onClick={() => setDeleting(connection.id)}
                >
                  Delete
                </button>
                {deleting === connection.id && (
                  <div role="group" aria-label="Confirm connection deletion">
                    <p>Delete {connection.name}? Existing Confluence pages will remain.</p>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busy}
                      onClick={async () => {
                        setBusy(true)
                        try {
                          await api.deleteConfluenceConnection(projectId, connection.id)
                          setDeleting(null)
                          await load()
                        } catch (cause) {
                          setError(getErrorMessage(cause, 'Delete failed'))
                        } finally {
                          setBusy(false)
                        }
                      }}
                    >
                      Confirm delete
                    </button>
                    <button type="button" className="btn btn-secondary btn-sm" onClick={() => setDeleting(null)}>
                      Keep connection
                    </button>
                  </div>
                )}
              </div>
            )}
          </div>
        )
      })}

      {canManage && !open && (
        <>
          <button
            type="button"
            className="btn btn-primary"
            disabled={bothDeploymentsDisabled}
            onClick={() => {
              setEditing(null)
              setDraft(blank(allowCloud ? 'cloud' : 'data_center'))
              setCidrDraft(null)
              setOpen(true)
              setNotice('')
            }}
          >
            Add Confluence connection
          </button>
          {bothDeploymentsDisabled && (
            <p className="capture-help" role="status">
              Confluence Cloud and Data Center targets are disabled by Confluence deployment governance above.
            </p>
          )}
        </>
      )}

      {canManage && open && (
        <section aria-label="Confluence connection editor">
          <fieldset className="capture-editor" disabled={busy}>
            <h3>{editing ? `Edit ${editing.name}` : 'Add Confluence connection'}</h3>
            <div className="capture-form-grid">
              <label>
                <span>Name</span>
                <input value={draft.name} onChange={e => setDraft({ ...draft, name: e.target.value })} />
              </label>

              <label>
                <span>Deployment type</span>
                <select
                  aria-label="Confluence deployment type"
                  value={draft.deployment_type || 'cloud'}
                  onChange={e => {
                    const nextType = e.target.value as ConfluenceDeploymentType
                    setDraft({
                      ...draft,
                      deployment_type: nextType,
                      auth_mode: nextType === 'data_center' ? 'bearer_pat' : 'basic',
                    })
                  }}
                >
                  <option value="cloud" disabled={!allowCloud && draft.deployment_type !== 'cloud'}>
                    Confluence Cloud{!allowCloud ? ' (disabled by admin)' : ''}
                  </option>
                  <option value="data_center" disabled={!allowDataCenter && draft.deployment_type !== 'data_center'}>
                    Confluence Data Center (Self-Managed / 8.5 LTS){!allowDataCenter ? ' (disabled by admin)' : ''}
                  </option>
                </select>
              </label>

              {editing && (editing.deployment_type || 'cloud') !== (draft.deployment_type || 'cloud') && (
                <p className="capture-help" role="status">
                  Switching deployment type preserves historical run records; future publishes will create or update pages under the new destination space and parent page.
                </p>
              )}

              {isDataCenter ? (
                <>
                  <label>
                    <span>Confluence Data Center base URL</span>
                    <input
                      type="url"
                      placeholder="https://confluence.contoso.com or https://tools.contoso.com/confluence"
                      value={draft.site_url}
                      onChange={e => setDraft({ ...draft, site_url: e.target.value })}
                    />
                  </label>
                  <label>
                    <span>Authentication method</span>
                    <select
                      aria-label="Confluence authentication method"
                      value={effectiveAuthMode}
                      onChange={e => setDraft({ ...draft, auth_mode: e.target.value as ConfluenceAuthMode })}
                    >
                      <option value="bearer_pat">Personal Access Token (Bearer)</option>
                      <option value="basic">REST API Basic Auth (Username + Password)</option>
                    </select>
                  </label>
                  {effectiveAuthMode === 'basic' && (
                    <label>
                      <span>Service account username</span>
                      <input value={draft.username || ''} onChange={e => setDraft({ ...draft, username: e.target.value })} />
                    </label>
                  )}
                  <label>
                    <span>Space key</span>
                    <input placeholder="PERF" value={draft.space_key || ''} onChange={e => setDraft({ ...draft, space_key: e.target.value })} />
                  </label>
                  <label>
                    <span>Parent page ID</span>
                    <input value={draft.parent_page_id} onChange={e => setDraft({ ...draft, parent_page_id: e.target.value })} />
                  </label>
                  <label>
                    <span>
                      {effectiveAuthMode === 'bearer_pat'
                        ? 'Personal Access Token project-secret reference'
                        : 'Password project-secret reference'}{' '}
                      {canRetainSavedToken && '(leave blank to keep saved reference)'}
                    </span>
                    <input
                      type="text"
                      autoComplete="off"
                      spellCheck={false}
                      value={draft.token_secret_name || ''}
                      onChange={e => setDraft({ ...draft, token_secret_name: e.target.value })}
                    />
                  </label>
                </>
              ) : (
                <>
                  <label>
                    <span>Confluence Cloud site URL</span>
                    <input
                      type="url"
                      placeholder="https://example.atlassian.net"
                      value={draft.site_url}
                      onChange={e => setDraft({ ...draft, site_url: e.target.value })}
                    />
                  </label>
                  <label>
                    <span>Atlassian account email</span>
                    <input type="email" value={draft.email} onChange={e => setDraft({ ...draft, email: e.target.value })} />
                  </label>
                  <label>
                    <span>Space ID</span>
                    <input value={draft.space_id} onChange={e => setDraft({ ...draft, space_id: e.target.value })} />
                  </label>
                  <label>
                    <span>Parent page ID</span>
                    <input value={draft.parent_page_id} onChange={e => setDraft({ ...draft, parent_page_id: e.target.value })} />
                  </label>
                  <label>
                    <span>API token project-secret reference {canRetainSavedToken && '(leave blank to keep saved reference)'}</span>
                    <input
                      type="text"
                      autoComplete="off"
                      spellCheck={false}
                      value={draft.token_secret_name || ''}
                      onChange={e => setDraft({ ...draft, token_secret_name: e.target.value })}
                    />
                  </label>
                </>
              )}

              <label className="capture-checkbox">
                <input
                  type="checkbox"
                  checked={draft.enabled}
                  onChange={e =>
                    setDraft({
                      ...draft,
                      enabled: e.target.checked,
                      auto_publish: e.target.checked ? draft.auto_publish : false,
                    })
                  }
                />
                <span>Enable connection</span>
              </label>

              <label className="capture-checkbox">
                <input
                  type="checkbox"
                  checked={draft.auto_publish}
                  disabled={!draft.enabled || (!publicURL && !draft.auto_publish) || automaticDestinationTaken}
                  onChange={e => setDraft({ ...draft, auto_publish: e.target.checked })}
                />
                <span>Automatically publish archived runs</span>
              </label>

              {isDataCenter && (
                <>
                  <label>
                    <span>Trusted Root CA PEM {editing?.has_custom_ca && '(saved custom CA retained unless replaced)'}</span>
                    <textarea
                      disabled={!canApprovePrivateNetworks}
                      placeholder={
                        editing?.has_custom_ca && !canApprovePrivateNetworks
                          ? 'Saved system-admin custom Root CA is retained'
                          : '-----BEGIN CERTIFICATE-----'
                      }
                      value={draft.ca_pem || ''}
                      onChange={e => setDraft({ ...draft, ca_pem: e.target.value, clear_custom_ca: false })}
                    />
                  </label>
                  {editing?.has_custom_ca && canApprovePrivateNetworks && (
                    <label className="capture-checkbox">
                      <input
                        type="checkbox"
                        checked={Boolean(draft.clear_custom_ca)}
                        onChange={e => {
                          const clear = e.target.checked
                          setDraft({
                            ...draft,
                            clear_custom_ca: clear,
                            ...(clear ? { ca_pem: '' } : {}),
                          })
                        }}
                      />
                      <span>Clear saved custom Root CA</span>
                    </label>
                  )}
                  <label>
                    <span>Approved private CIDRs (one per line)</span>
                    <textarea
                      disabled={!canApprovePrivateNetworks}
                      placeholder={
                        editing?.has_approved_private_networks && !canApprovePrivateNetworks
                          ? 'Saved system-admin network approvals are retained'
                          : '10.20.0.0/16'
                      }
                      value={cidrDraft ?? (draft.approved_cidrs || []).join('\n')}
                      onChange={e => {
                        setCidrDraft(e.target.value)
                        const parsed = e.target.value.split(/[\s,]+/).filter(Boolean)
                        setDraft({
                          ...draft,
                          approved_cidrs: parsed.length === 0 && (!editing || !editing.approved_cidrs?.length) ? undefined : parsed,
                        })
                      }}
                    />
                    {!canApprovePrivateNetworks && (
                      <small className="capture-help">System administrators approve private network ranges and unallowlisted Data Center hosts.</small>
                    )}
                  </label>
                </>
              )}

              {!publicURL && (
                <p className="capture-help">
                  Set APEXLOAD_PUBLIC_URL or Confluence Public APEX Load base URL to enable automatic publishing and link back to full reports.
                </p>
              )}
              {automaticDestinationTaken && (
                <p className="capture-help">Another Confluence connection is already the automatic destination for this project.</p>
              )}
            </div>

            <div className="capture-actions">
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={!draft.name.trim() || missingEnabledRequired}
                onClick={() => void save()}
              >
                {busy ? 'Saving…' : 'Save connection'}
              </button>
              <button type="button" className="btn btn-secondary btn-sm" onClick={reset}>
                Discard draft
              </button>
            </div>
          </fieldset>
        </section>
      )}
    </div>
  )
}
