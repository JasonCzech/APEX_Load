import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { notifyAdminSupportStatusChanged } from '../hooks/AdminSupportContext'
import { useSupportApi } from '../hooks/api/useSupportApi'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { DashboardAdminSupportSettings } from '../types/settings'
import type {
  AdminSupportRequestDetailResponse,
  AdminSupportRequestItem,
  AdminSupportStatus,
  AdminSupportTestWebhookResponse,
} from '../types/support'
import { formatDateTime } from '../utils/dateTime'
import { getErrorMessage } from '../utils/errorUtils'
import { confirmAction } from './ux/confirmAction'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import './AdminSupport.css'

const DEFAULT_ADMIN_SUPPORT_AUTH_BASE_URL = 'https://login.microsoftonline.com'
const DEFAULT_ADMIN_SUPPORT_SCOPE = 'https://service.flow.microsoft.com/.default'

export interface AdminSupportSettingsPanelProps {
  value: DashboardAdminSupportSettings
  savedRevision?: string
  onChange: (next: DashboardAdminSupportSettings) => void
  onCredentialsChanged?: (patch: {
    has_stored_webhook_url: boolean
    has_stored_client_secret: boolean
    webhook_host?: string
  }) => void
  hasUnsavedChanges?: boolean
  canEdit?: boolean
  canManage?: boolean
  fieldIssues?: (field: string) => string[]
  onFieldBlur?: (field: string) => void
  selectedResourceId?: string
  onSelectResourceId?: (resourceId?: string) => void
}

function isStalePendingDelivery(item: AdminSupportRequestItem): boolean {
  if (item.delivery_status !== 'pending') return false
  if (item.delivery_attempts === 0) return true
  const updatedMs = Date.parse(item.updated_at || item.created_at)
  if (Number.isNaN(updatedMs)) return true
  return Date.now() - updatedMs >= 30_000
}

function canRetryDelivery(item: AdminSupportRequestItem): boolean {
  return item.delivery_status === 'failed' || isStalePendingDelivery(item)
}

function formatShortTimestamp(value?: string): string {
  if (!value) return ''
  return formatDateTime(value)
}

export default function AdminSupportSettingsPanel({
  value,
  savedRevision,
  onChange,
  onCredentialsChanged,
  hasUnsavedChanges = false,
  canEdit = true,
  canManage,
  fieldIssues,
  onFieldBlur,
  selectedResourceId,
  onSelectResourceId,
}: AdminSupportSettingsPanelProps) {
  const effectiveCanManage = canManage ?? canEdit
  const canEditRef = useRef(canEdit)
  canEditRef.current = canEdit
  const canManageRef = useRef(effectiveCanManage)
  canManageRef.current = effectiveCanManage
  const idPrefix = useId()
  const domId = (name: string) => `${idPrefix}-${name}`
  const descId = (name: string) => `${domId(name)}-desc`

  const field = (key: string, defaultDescId?: string) => {
    const messages = fieldIssues?.(key) || []
    return {
      props: {
        'aria-invalid': messages.length > 0 ? ('true' as const) : ('false' as const),
        'aria-describedby': messages.length
          ? `${defaultDescId ? `${defaultDescId} ` : ''}settings-issue-${key}`
          : defaultDescId,
        onBlur: () => onFieldBlur?.(key),
      } as const,
      issues: messages.length ? (
        <div id={`settings-issue-${key}`} role="alert">
          {messages.map(message => (
            <p key={message} className="settings-error-inline settings-field-error">{message}</p>
          ))}
        </div>
      ) : null,
    }
  }

  const dashboardURLField = field('admin_support.dashboard_base_url', descId('dashboard-base-url'))
  const channelLabelField = field('admin_support.channel_label', descId('channel-label'))
  const guidanceField = field('admin_support.guidance', descId('guidance'))
  const authModeField = field('admin_support.entra_auth_mode', descId('entra-auth-mode'))
  const tenantIdField = field('admin_support.tenant_id', descId('tenant-id'))
  const clientIdField = field('admin_support.client_id', descId('client-id'))
  const authBaseURLField = field('admin_support.auth_base_url', descId('auth-base-url'))
  const scopeField = field('admin_support.scope', descId('scope'))
  const secretEnvField = field('admin_support.client_secret_env_var', descId('client-secret-env'))
  const webhookEnvField = field('admin_support.webhook_url_env_var', descId('webhook-url-env'))
  const retentionField = field('admin_support.retention_days', descId('retention-days'))

  const {
    saveAdminSupportCredentials,
    deleteAdminSupportCredentials,
    testAdminSupportWebhook,
    listAdminSupportRequests,
    getAdminSupportRequest,
    updateAdminSupportRequestStatus,
    retryAdminSupportDelivery,
  } = useSupportApi()
  const [webhookInput, setWebhookInput] = useState('')
  const [clientSecretInput, setClientSecretInput] = useState('')
  const [credBusy, setCredBusy] = useState(false)
  const [credMessage, setCredMessage] = useState('')
  const [credError, setCredError] = useState('')
  const saveCredentialsRef = useRef<() => Promise<boolean>>(async () => false)
  const credentialsDirty = Boolean(webhookInput.trim() || clientSecretInput.trim())
  const credentialsGuard = useMemo<NavigationGuard>(() => ({
    id: 'admin-support-credentials-draft',
    label: 'Admin support credentials draft',
    isDirty: () => Boolean(webhookInput.trim() || clientSecretInput.trim()),
    save: () => saveCredentialsRef.current(),
    discard: () => {
      setWebhookInput('')
      setClientSecretInput('')
    },
    canSave: canEdit && !hasUnsavedChanges,
  }), [canEdit, clientSecretInput, hasUnsavedChanges, webhookInput])
  useNavigationGuard(credentialsGuard, credentialsDirty)

  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<AdminSupportTestWebhookResponse | null>(null)
  const [testError, setTestError] = useState('')

  // Triage inbox state
  const [statusFilter, setStatusFilter] = useState<'all' | AdminSupportStatus>('all')
  const [requestsLoading, setRequestsLoading] = useState(false)
  const [requestsError, setRequestsError] = useState('')
  const [requests, setRequests] = useState<AdminSupportRequestItem[]>([])
  const [requestsTotal, setRequestsTotal] = useState(0)

  const [activeRequestId, setActiveRequestId] = useState<string>(selectedResourceId || '')
  const activeRequestIdRef = useRef<string>(selectedResourceId || '')
  activeRequestIdRef.current = activeRequestId
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailError, setDetailError] = useState('')
  const [detail, setDetail] = useState<AdminSupportRequestDetailResponse | null>(null)
  const [actionBusy, setActionBusy] = useState(false)
  const [actionFeedback, setActionFeedback] = useState('')
  const [actionError, setActionError] = useState('')
  const [copyFeedback, setCopyFeedback] = useState('')
  const [retentionDraft, setRetentionDraft] = useState<string | null>(null)
  const inspectorHeadingRef = useRef<HTMLHeadingElement | null>(null)
  const listReqSeqRef = useRef(0)
  const detailReqSeqRef = useRef(0)

  const prevSelectedResourceIdRef = useRef<string | undefined>(selectedResourceId)
  useEffect(() => {
    const prev = prevSelectedResourceIdRef.current
    prevSelectedResourceIdRef.current = selectedResourceId
    if (selectedResourceId !== undefined) {
      activeRequestIdRef.current = selectedResourceId
      setActiveRequestId(selectedResourceId)
    } else if (prev !== undefined && prev !== '') {
      activeRequestIdRef.current = ''
      setActiveRequestId('')
    }
  }, [selectedResourceId])

  useEffect(() => {
    if (effectiveCanManage) return
    listReqSeqRef.current += 1
    detailReqSeqRef.current += 1
    setRequests([])
    setRequestsTotal(0)
    setRequestsError('')
    setRequestsLoading(false)
    setDetail(null)
    setDetailError('')
    setDetailLoading(false)
    setWebhookInput('')
    setClientSecretInput('')
    setCredMessage('')
    setCredError('')
    setTestResult(null)
    setTestError('')
    setActionFeedback('')
    setActionError('')
    setCopyFeedback('')
  }, [effectiveCanManage])

  const loadRequests = useCallback(async () => {
    const seq = ++listReqSeqRef.current
    if (!canEdit || !canEditRef.current) {
      setRequests([])
      setRequestsTotal(0)
      setRequestsError('')
      setRequestsLoading(false)
      return
    }
    setRequestsLoading(true)
    setRequestsError('')
    try {
      const response = await listAdminSupportRequests({
        status: statusFilter === 'all' ? undefined : statusFilter,
        limit: 50,
      })
      if (seq !== listReqSeqRef.current || !canEditRef.current) return
      setRequests(response.requests || [])
      setRequestsTotal(response.total || 0)
    } catch (error) {
      if (seq !== listReqSeqRef.current || !canEditRef.current) return
      setRequestsError(getErrorMessage(error, 'Failed to load support requests'))
    } finally {
      if (seq === listReqSeqRef.current) {
        setRequestsLoading(false)
      }
    }
  }, [canEdit, listAdminSupportRequests, statusFilter])

  useEffect(() => {
    void loadRequests()
  }, [loadRequests])

  const loadRequestDetail = useCallback(async (requestId: string) => {
    const seq = ++detailReqSeqRef.current
    if (!canEdit || !canEditRef.current || !requestId) {
      setDetail(null)
      setDetailError('')
      setDetailLoading(false)
      return
    }
    setDetailLoading(true)
    setDetailError('')
    try {
      const loaded = await getAdminSupportRequest(requestId)
      if (seq !== detailReqSeqRef.current || !canEditRef.current || activeRequestIdRef.current !== requestId) return
      setDetail(loaded)
      window.setTimeout(() => {
        if (seq === detailReqSeqRef.current && canEditRef.current && activeRequestIdRef.current === requestId) {
          inspectorHeadingRef.current?.focus({ preventScroll: false })
        }
      }, 0)
    } catch (error) {
      if (seq !== detailReqSeqRef.current || !canEditRef.current || activeRequestIdRef.current !== requestId) return
      setDetail(null)
      setDetailError(getErrorMessage(error, 'Failed to load support diagnostic bundle'))
    } finally {
      if (seq === detailReqSeqRef.current) {
        setDetailLoading(false)
      }
    }
  }, [canEdit, getAdminSupportRequest])

  useEffect(() => {
    if (!activeRequestId) {
      detailReqSeqRef.current += 1
      setDetail(null)
      setDetailError('')
      setDetailLoading(false)
      return
    }
    void loadRequestDetail(activeRequestId)
  }, [activeRequestId, loadRequestDetail])

  const selectRequest = (requestId?: string) => {
    const next = requestId || ''
    activeRequestIdRef.current = next
    setActiveRequestId(next)
    setActionFeedback('')
    setActionError('')
    setCopyFeedback('')
    onSelectResourceId?.(next || undefined)
  }

  const update = (patch: Partial<DashboardAdminSupportSettings>) => {
    setTestResult(null)
    setTestError('')
    setCredMessage('')
    setCredError('')
    onChange({ ...value, ...patch })
  }

  const applyCredentialResponse = (response: {
    has_stored_webhook_url: boolean
    has_stored_client_secret: boolean
    webhook_host?: string
  }) => {
    if (onCredentialsChanged) {
      onCredentialsChanged(response)
    } else {
      onChange({
        ...value,
        has_stored_webhook_url: response.has_stored_webhook_url,
        has_stored_client_secret: response.has_stored_client_secret,
        webhook_host: response.webhook_host,
      })
    }
    notifyAdminSupportStatusChanged()
  }

  const saveWebhookURL = async (): Promise<boolean> => {
    const trimmed = webhookInput.trim()
    if (!canEditRef.current || !trimmed) return false
    setCredBusy(true)
    setCredMessage('')
    setCredError('')
    setTestResult(null)
    setTestError('')
    try {
      const res = await saveAdminSupportCredentials({ webhook_url: trimmed })
      if (!canManageRef.current) return false
      setWebhookInput('')
      applyCredentialResponse(res)
      setCredMessage('Stored Teams Workflows webhook URL saved.')
      return true
    } catch (error) {
      if (!canManageRef.current) return false
      setCredError(getErrorMessage(error, 'Failed to save Teams Workflows webhook URL'))
      return false
    } finally {
      setCredBusy(false)
    }
  }

  const removeWebhookURL = async () => {
    if (!canEditRef.current) return
    const accepted = await confirmAction(
      'Remove the stored Teams Workflows webhook URL? Delivery will fall back to the environment variable if configured.',
      { title: 'Remove stored webhook URL?', confirmLabel: 'Remove URL', destructive: true },
    )
    if (!accepted || !canEditRef.current) return
    setCredBusy(true)
    setCredMessage('')
    setCredError('')
    setTestResult(null)
    setTestError('')
    try {
      const res = await deleteAdminSupportCredentials('webhook_url')
      if (!canManageRef.current) return
      applyCredentialResponse(res)
      setCredMessage('Stored Teams Workflows webhook URL removed.')
    } catch (error) {
      if (!canManageRef.current) return
      setCredError(getErrorMessage(error, 'Failed to remove stored webhook URL'))
    } finally {
      setCredBusy(false)
    }
  }

  const saveClientSecret = async (): Promise<boolean> => {
    const trimmed = clientSecretInput.trim()
    if (!canEditRef.current || !trimmed) return false
    setCredBusy(true)
    setCredMessage('')
    setCredError('')
    setTestResult(null)
    setTestError('')
    try {
      const res = await saveAdminSupportCredentials({ client_secret: trimmed })
      if (!canManageRef.current) return false
      setClientSecretInput('')
      applyCredentialResponse(res)
      setCredMessage('Stored Microsoft Entra client secret saved.')
      return true
    } catch (error) {
      if (!canManageRef.current) return false
      setCredError(getErrorMessage(error, 'Failed to save Microsoft Entra client secret'))
      return false
    } finally {
      setCredBusy(false)
    }
  }

  saveCredentialsRef.current = async () => {
    if (webhookInput.trim() && !(await saveWebhookURL())) return false
    if (clientSecretInput.trim() && !(await saveClientSecret())) return false
    return true
  }

  const removeClientSecret = async () => {
    if (!canEditRef.current) return
    const accepted = await confirmAction(
      'Remove the stored Microsoft Entra client secret? Authentication will fall back to the environment variable if configured.',
      { title: 'Remove stored client secret?', confirmLabel: 'Remove secret', destructive: true },
    )
    if (!accepted || !canEditRef.current) return
    setCredBusy(true)
    setCredMessage('')
    setCredError('')
    setTestResult(null)
    setTestError('')
    try {
      const res = await deleteAdminSupportCredentials('client_secret')
      if (!canManageRef.current) return
      applyCredentialResponse(res)
      setCredMessage('Stored Microsoft Entra client secret removed.')
    } catch (error) {
      if (!canManageRef.current) return
      setCredError(getErrorMessage(error, 'Failed to remove stored Microsoft Entra client secret'))
    } finally {
      setCredBusy(false)
    }
  }

  const sendTestCard = async () => {
    if (!canEditRef.current) return
    setTesting(true)
    setTestError('')
    setTestResult(null)
    try {
      const res = await testAdminSupportWebhook(savedRevision)
      if (!canManageRef.current) return
      setTestResult(res)
    } catch (error) {
      if (!canManageRef.current) return
      setTestError(getErrorMessage(error, 'Teams Workflows test card failed'))
    } finally {
      setTesting(false)
    }
  }

  const transitionStatus = async (item: AdminSupportRequestItem, nextStatus: AdminSupportStatus) => {
    if (!canEditRef.current) return
    setActionBusy(true)
    setActionFeedback('')
    setActionError('')
    try {
      const updated = await updateAdminSupportRequestStatus(item.id, item.status, nextStatus)
      if (!canManageRef.current) return
      if (canEditRef.current && activeRequestIdRef.current === item.id) {
        detailReqSeqRef.current += 1
        setDetailLoading(false)
        setDetail(prev => ({
          request: updated.request,
          diagnostic_bundle: updated.diagnostic_bundle ?? (prev?.request.id === item.id ? prev.diagnostic_bundle : undefined),
        }))
      }
      setActionFeedback(`Request ${item.id} marked ${nextStatus}.`)
      if (canEditRef.current) await loadRequests()
    } catch (error) {
      if (!canManageRef.current) return
      setActionError(`Request ${item.id}: ${getErrorMessage(error, 'Unable to update request status')}`)
      if (canEditRef.current) {
        await loadRequests()
        if (canEditRef.current && activeRequestIdRef.current === item.id) await loadRequestDetail(item.id)
      }
    } finally {
      setActionBusy(false)
    }
  }

  const retryDelivery = async (requestId: string) => {
    if (!canEditRef.current) return
    setActionBusy(true)
    setActionFeedback('')
    setActionError('')
    try {
      const updated = await retryAdminSupportDelivery(requestId)
      if (!canManageRef.current) return
      if (canEditRef.current && activeRequestIdRef.current === requestId) {
        detailReqSeqRef.current += 1
        setDetailLoading(false)
        setDetail(prev => ({
          request: updated.request,
          diagnostic_bundle: updated.diagnostic_bundle ?? (prev?.request.id === requestId ? prev.diagnostic_bundle : undefined),
        }))
      }
      setActionFeedback(`Teams Workflows delivery succeeded for ${requestId}.`)
      if (canEditRef.current) await loadRequests()
    } catch (error) {
      if (!canManageRef.current) return
      setActionError(`Request ${requestId}: ${getErrorMessage(error, 'Teams Workflows delivery retry failed')}`)
      if (canEditRef.current) {
        await loadRequests()
        if (canEditRef.current && activeRequestIdRef.current === requestId) await loadRequestDetail(requestId)
      }
    } finally {
      setActionBusy(false)
    }
  }

  const copyBundleJSON = async () => {
    if (!detail?.diagnostic_bundle) return
    const text = JSON.stringify(detail.diagnostic_bundle, null, 2)
    try {
      await navigator.clipboard.writeText(text)
      setCopyFeedback('Diagnostic bundle JSON copied to clipboard.')
    } catch {
      setCopyFeedback('Unable to copy automatically; select and copy the JSON below.')
    }
  }

  const keyStorageUnavailable = value.key_storage_available === false
  const authMode = value.entra_auth_mode === 'workload_identity' ? 'workload_identity' : 'client_secret'
  const activeWebhookSource = value.has_stored_webhook_url ? 'stored' : value.has_env_webhook_url ? 'env' : 'none'
  const activeSecretSource = authMode === 'workload_identity'
    ? (value.workload_identity_available ? 'workload_identity' : 'none')
    : (value.has_stored_client_secret ? 'stored' : value.has_env_client_secret ? 'env' : 'none')

  return (
    <div className="settings-subsection">
      <div className="settings-manager-summary">
        <div>
          <span className="setting-label">Admin support channel</span>
          <span className="setting-desc">
            Deliver operator assistance requests and bug reports to an administrator Microsoft Teams Workflows channel using Microsoft Entra bearer authentication, while keeping scrubbed diagnostic bundles inside APEX Load.
          </span>
        </div>
        <strong>{value.enabled ? 'Enabled' : 'Disabled'}</strong>
      </div>

      <div className="setting-row" data-setting-field="admin_support.enabled">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('enabled')}>Enable admin support channel</label>
          <span id={descId('enabled')} className="setting-desc">
            Shows the Ask admin button and command palette action across the workspace once credentials and Dashboard base URL are configured.
          </span>
        </div>
        <label className="settings-checkbox-label" htmlFor={domId('enabled')}>
          <input
            id={domId('enabled')}
            aria-describedby={descId('enabled')}
            type="checkbox"
            checked={value.enabled}
            disabled={!canEdit}
            onChange={event => update({ enabled: event.target.checked })}
          />
          <span>Enabled</span>
        </label>
      </div>

      <div className="setting-row" data-setting-field="admin_support.dashboard_base_url">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('dashboard-base-url')}>Dashboard base URL</label>
          <span id={descId('dashboard-base-url')} className="setting-desc">
            Required when enabled. Microsoft Teams cards link here so system administrators can open the scrubbed diagnostic bundle in APEX Load (log text is never sent to Teams).
          </span>
        </div>
        <input
          id={domId('dashboard-base-url')}
          type="text"
          autoCorrect="off"
          autoCapitalize="none"
          spellCheck={false}
          {...dashboardURLField.props}
          className="settings-input cell-mono"
          value={value.dashboard_base_url || ''}
          disabled={!canEdit}
          onChange={event => update({ dashboard_base_url: event.target.value })}
          placeholder="https://apexload.corp.example"
        />
        {dashboardURLField.issues}
      </div>

      <div className="setting-row" data-setting-field="admin_support.channel_label">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('channel-label')}>Channel label</label>
          <span id={descId('channel-label')} className="setting-desc">
            Optional display name shown in the Ask admin dialog (for example, #apex-admin-support).
          </span>
        </div>
        <input
          id={domId('channel-label')}
          type="text"
          maxLength={120}
          {...channelLabelField.props}
          className="settings-input"
          value={value.channel_label || ''}
          disabled={!canEdit}
          onChange={event => update({ channel_label: event.target.value })}
          placeholder="#apex-admin-support"
        />
        {channelLabelField.issues}
      </div>

      <div className="setting-row" data-setting-field="admin_support.guidance">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('guidance')}>Operator guidance</label>
          <span id={descId('guidance')} className="setting-desc">
            Optional instructions shown at the top of the Ask admin dialog (up to 500 characters).
          </span>
        </div>
        <textarea
          id={domId('guidance')}
          rows={2}
          maxLength={500}
          {...guidanceField.props}
          className="settings-input"
          value={value.guidance || ''}
          disabled={!canEdit}
          onChange={event => update({ guidance: event.target.value })}
          placeholder="Include what you expected and the active run or script ID."
        />
        {guidanceField.issues}
      </div>

      <div className="setting-row" data-setting-field="admin_support.entra_auth_mode">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('entra-auth-mode')}>Entra authentication mode</label>
          <span id={descId('entra-auth-mode')} className="setting-desc">
            Every Teams Workflows trigger call requires a Microsoft Entra bearer token (configure your Power Automate trigger for Specific users in my tenant and allow the service principal Enterprise Application Object ID).
          </span>
        </div>
        <select
          id={domId('entra-auth-mode')}
          {...authModeField.props}
          className="settings-input"
          value={authMode}
          disabled={!canEdit}
          onChange={event => update({ entra_auth_mode: event.target.value })}
        >
          <option value="client_secret">Entra client secret</option>
          <option value="workload_identity">AKS Workload Identity</option>
        </select>
        {authModeField.issues}
      </div>

      <div className="setting-row" data-setting-field="admin_support.tenant_id">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('tenant-id')}>Tenant ID</label>
          <span id={descId('tenant-id')} className="setting-desc">
            Microsoft Entra directory (tenant) GUID owning the app registration and Power Automate workflow.
          </span>
        </div>
        <input
          id={domId('tenant-id')}
          type="text"
          autoCorrect="off"
          autoCapitalize="none"
          spellCheck={false}
          {...tenantIdField.props}
          className="settings-input cell-mono"
          value={value.tenant_id || ''}
          disabled={!canEdit}
          onChange={event => update({ tenant_id: event.target.value })}
          placeholder="00000000-0000-0000-0000-000000000000"
        />
        {tenantIdField.issues}
      </div>

      <div className="setting-row" data-setting-field="admin_support.client_id">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('client-id')}>Client ID</label>
          <span id={descId('client-id')} className="setting-desc">
            Application (client) GUID of the Microsoft Entra app registration used to mint Power Automate bearer tokens.
          </span>
        </div>
        <input
          id={domId('client-id')}
          type="text"
          autoCorrect="off"
          autoCapitalize="none"
          spellCheck={false}
          {...clientIdField.props}
          className="settings-input cell-mono"
          value={value.client_id || ''}
          disabled={!canEdit}
          onChange={event => update({ client_id: event.target.value })}
          placeholder="00000000-0000-0000-0000-000000000000"
        />
        {clientIdField.issues}
      </div>

      <div className="setting-row" data-setting-field="admin_support.auth_base_url">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('auth-base-url')}>Authority base URL</label>
          <span id={descId('auth-base-url')} className="setting-desc">
            Microsoft Entra authority host (restricted to login.microsoftonline.com or sovereign Microsoft Entra clouds).
          </span>
        </div>
        <input
          id={domId('auth-base-url')}
          type="text"
          autoCorrect="off"
          autoCapitalize="none"
          spellCheck={false}
          {...authBaseURLField.props}
          className="settings-input cell-mono"
          value={value.auth_base_url ?? DEFAULT_ADMIN_SUPPORT_AUTH_BASE_URL}
          disabled={!canEdit}
          onChange={event => update({ auth_base_url: event.target.value })}
          placeholder={DEFAULT_ADMIN_SUPPORT_AUTH_BASE_URL}
        />
        {authBaseURLField.issues}
      </div>

      <div className="setting-row" data-setting-field="admin_support.scope">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('scope')}>OAuth scope</label>
          <span id={descId('scope')} className="setting-desc">
            Power Platform OAuth2 client-credentials scope ending in /.default.
          </span>
        </div>
        <input
          id={domId('scope')}
          type="text"
          autoCorrect="off"
          autoCapitalize="none"
          spellCheck={false}
          {...scopeField.props}
          className="settings-input cell-mono"
          value={value.scope ?? DEFAULT_ADMIN_SUPPORT_SCOPE}
          disabled={!canEdit}
          onChange={event => update({ scope: event.target.value })}
          placeholder={DEFAULT_ADMIN_SUPPORT_SCOPE}
        />
        {scopeField.issues}
      </div>

      {authMode === 'workload_identity' ? (
        <div className="settings-manager-summary">
          <div>
            <span className="setting-label">AKS Workload Identity status</span>
            <span className="setting-desc">
              {value.workload_identity_available
                ? 'Detected AZURE_FEDERATED_TOKEN_FILE on the controller pod.'
                : 'AZURE_FEDERATED_TOKEN_FILE is not mounted on the controller pod. Mount AKS Workload Identity or switch to Entra client secret.'}
            </span>
          </div>
          <strong>{value.workload_identity_available ? 'Ready' : 'Unavailable'}</strong>
        </div>
      ) : (
        <>
          <div className="setting-row" data-setting-field="admin_support.client_secret_env_var">
            <div className="setting-info">
              <label className="setting-label" htmlFor={domId('client-secret-env')}>Client secret environment variable</label>
              <span id={descId('client-secret-env')} className="setting-desc">
                {value.has_env_client_secret
                  ? 'Detected in controller environment. A stored client secret below takes precedence when configured.'
                  : 'Optional controller environment variable starting with APEXLOAD_. Stored client secret takes precedence when configured.'}
              </span>
            </div>
            <input
              id={domId('client-secret-env')}
              type="text"
              autoComplete="off"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              {...secretEnvField.props}
              className="settings-input cell-mono"
              value={value.client_secret_env_var || ''}
              disabled={!canEdit}
              onChange={event => update({ client_secret_env_var: event.target.value })}
              placeholder="APEXLOAD_ADMIN_SUPPORT_ENTRA_CLIENT_SECRET"
            />
            {secretEnvField.issues}
          </div>

          <div className="setting-row" data-setting-field="admin_support.stored_client_secret">
            <div className="setting-info">
              <label className="setting-label" htmlFor={domId('stored-client-secret')}>Stored client secret</label>
              <span id={descId('stored-client-secret')} className="setting-desc">
                Active source: {activeSecretSource}.{' '}
                {value.has_stored_client_secret
                  ? 'Encrypted at rest and bound to the saved Tenant ID, Client ID, and Authority base URL.'
                  : keyStorageUnavailable
                    ? 'Controller key storage unavailable; set APEXLOAD_WRAPPING_MASTER_KEY or use a client secret environment variable.'
                    : 'No stored Microsoft Entra client secret configured.'}
                {hasUnsavedChanges && !keyStorageUnavailable
                  ? ' Save pending settings first before storing a client secret.'
                  : ''}
              </span>
            </div>
            <div className="settings-inline-actions">
              <input
                id={domId('stored-client-secret')}
                aria-describedby={descId('stored-client-secret')}
                type="password"
                autoComplete="new-password"
                className="settings-input cell-mono"
                value={clientSecretInput}
                disabled={!canEdit || credBusy || keyStorageUnavailable}
                onChange={event => setClientSecretInput(event.target.value)}
                placeholder={value.has_stored_client_secret ? 'Enter new secret to replace stored secret' : 'Microsoft Entra client secret'}
              />
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => void saveClientSecret()}
                disabled={!canEdit || credBusy || !clientSecretInput.trim() || keyStorageUnavailable || hasUnsavedChanges}
              >
                {credBusy ? 'Saving…' : 'Save client secret'}
              </button>
              {value.has_stored_client_secret && (
                <button
                  type="button"
                  className="btn btn-danger-outline btn-sm"
                  onClick={() => void removeClientSecret()}
                  disabled={!canEdit || credBusy || keyStorageUnavailable}
                >
                  Remove secret
                </button>
              )}
            </div>
          </div>
        </>
      )}

      <div className="setting-row" data-setting-field="admin_support.webhook_url_env_var">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('webhook-url-env')}>Webhook URL environment variable</label>
          <span id={descId('webhook-url-env')} className="setting-desc">
            {value.has_env_webhook_url
              ? 'Detected in controller environment. A stored webhook URL below takes precedence when configured.'
              : 'Optional controller environment variable starting with APEXLOAD_ holding the Microsoft Teams Workflows trigger URL.'}
          </span>
        </div>
        <input
          id={domId('webhook-url-env')}
          type="text"
          autoComplete="off"
          autoCorrect="off"
          autoCapitalize="none"
          spellCheck={false}
          {...webhookEnvField.props}
          className="settings-input cell-mono"
          value={value.webhook_url_env_var || ''}
          disabled={!canEdit}
          onChange={event => update({ webhook_url_env_var: event.target.value })}
          placeholder="APEXLOAD_ADMIN_SUPPORT_TEAMS_WEBHOOK_URL"
        />
        {webhookEnvField.issues}
      </div>

      <div className="setting-row" data-setting-field="admin_support.stored_webhook_url">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('stored-webhook-url')}>Stored webhook URL</label>
          <span id={descId('stored-webhook-url')} className="setting-desc">
            Active webhook source: {activeWebhookSource}
            {value.webhook_host ? ` (${value.webhook_host})` : ''}.{' '}
            {value.has_stored_webhook_url
              ? 'Encrypted at rest via envelope key wrapping (write-only).'
              : keyStorageUnavailable
                ? 'Controller key storage unavailable; set APEXLOAD_WRAPPING_MASTER_KEY or use a webhook URL environment variable.'
                : 'Enter a Workflows for Microsoft Teams / Power Automate trigger URL (*.api.powerplatform.com or *.logic.azure.com).'}
          </span>
        </div>
        <div className="settings-inline-actions">
          <input
            id={domId('stored-webhook-url')}
            aria-describedby={descId('stored-webhook-url')}
            type="password"
            autoComplete="new-password"
            className="settings-input cell-mono"
            value={webhookInput}
            disabled={!canEdit || credBusy || keyStorageUnavailable}
            onChange={event => setWebhookInput(event.target.value)}
            placeholder={value.has_stored_webhook_url ? 'Enter new URL to replace stored URL' : 'https://...api.powerplatform.com/...'}
          />
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void saveWebhookURL()}
            disabled={!canEdit || credBusy || !webhookInput.trim() || keyStorageUnavailable}
          >
            {credBusy ? 'Saving…' : 'Save webhook URL'}
          </button>
          {value.has_stored_webhook_url && (
            <button
              type="button"
              className="btn btn-danger-outline btn-sm"
              onClick={() => void removeWebhookURL()}
              disabled={!canEdit || credBusy || keyStorageUnavailable}
            >
              Remove URL
            </button>
          )}
        </div>
      </div>

      {canEdit && credError && <div className="settings-error settings-error-inline" role="alert">{credError}</div>}
      {canEdit && credMessage && <div className="settings-notice" role="status">{credMessage}</div>}

      <div className="setting-row" data-setting-field="admin_support.allow_agent_requests">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('allow-agent')}>Allow AI and MCP agent requests</label>
          <span id={descId('allow-agent')} className="setting-desc">
            Off by default. Permits service accounts and MCP tools to submit user-confirmed support requests. Human requests opened from the AI companion panel are always allowed when the channel is enabled.
          </span>
        </div>
        <label className="settings-checkbox-label" htmlFor={domId('allow-agent')}>
          <input
            id={domId('allow-agent')}
            aria-describedby={descId('allow-agent')}
            type="checkbox"
            checked={Boolean(value.allow_agent_requests)}
            disabled={!canEdit}
            onChange={event => update({ allow_agent_requests: event.target.checked })}
          />
          <span>Allowed</span>
        </label>
      </div>

      <div className="setting-row" data-setting-field="admin_support.retention_days">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('retention-days')}>Resolved bundle retention (days)</label>
          <span id={descId('retention-days')} className="setting-desc">
            Days to retain resolved support requests before automatic pruning (1–365 days; open and acknowledged requests are preserved up to 1,000 rows).
          </span>
        </div>
        <input
          id={domId('retention-days')}
          type="number"
          min={1}
          max={365}
          step={1}
          placeholder="30"
          aria-invalid={retentionField.props['aria-invalid']}
          aria-describedby={retentionField.props['aria-describedby']}
          className="settings-input settings-input-number"
          value={retentionDraft !== null ? retentionDraft : String(value.retention_days ?? 30)}
          disabled={!canEdit}
          onChange={(event) => {
            const raw = event.target.value
            setRetentionDraft(raw)
            if (raw === '') {
              update({ retention_days: undefined })
              return
            }
            const parsed = Number(raw)
            if (!Number.isNaN(parsed)) {
              update({ retention_days: parsed })
            }
          }}
          onBlur={() => {
            if (retentionDraft === '') {
              setRetentionDraft(null)
              if (value.retention_days === undefined) {
                update({ retention_days: 30 })
              }
            } else {
              setRetentionDraft(null)
            }
            retentionField.props.onBlur()
          }}
        />
        {retentionField.issues}
      </div>

      <div className="setting-row">
        <div className="setting-info">
          <span className="setting-label">Test Microsoft Teams workflow</span>
          <span className="setting-desc">
            Save pending settings and credentials first—sends a verification Adaptive Card with an Entra bearer token to the configured workflow.
          </span>
        </div>
        <div className="settings-inline-actions">
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void sendTestCard()}
            disabled={testing || !canEdit || hasUnsavedChanges || !value.enabled}
          >
            {testing ? 'Sending…' : 'Send test card'}
          </button>
        </div>
      </div>
      {canEdit && testError && <div className="settings-error" role="alert">{testError}</div>}
      {canEdit && testResult && (
        <div className="settings-manager-summary" data-testid="admin-support-test-result" role="status">
          <div className="setting-info">
            <span className="setting-label">{testResult.ok ? 'Test card accepted' : 'Test card failed'}</span>
            <span className="setting-desc">
              Microsoft Teams workflow ({testResult.webhook_host || 'configured endpoint'}) returned {testResult.delivery_status}.
            </span>
          </div>
        </div>
      )}

      {canEdit && (
        <div className="admin-support-inbox" data-testid="admin-support-inbox">
          <div className="admin-support-inbox-toolbar">
            <div className="setting-info">
              <span className="setting-label">Support requests ({requestsTotal})</span>
              <span className="setting-desc">
                Teams Workflows cards cannot be updated after posting; this page is the source of truth for request status.
              </span>
            </div>
            <div className="settings-inline-actions">
              <div className="ux-segmented-control" role="group" aria-label="Filter support requests by status">
                {(['all', 'open', 'acknowledged', 'resolved'] as const).map(filterValue => (
                  <button
                    key={filterValue}
                    type="button"
                    className={`ux-segmented-item${statusFilter === filterValue ? ' active' : ''}`}
                    aria-pressed={statusFilter === filterValue}
                    onClick={() => setStatusFilter(filterValue)}
                  >
                    {filterValue === 'all'
                      ? 'All'
                      : filterValue === 'open'
                        ? 'Open'
                        : filterValue === 'acknowledged'
                          ? 'Acknowledged'
                          : 'Resolved'}
                  </button>
                ))}
              </div>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => void loadRequests()}
                disabled={requestsLoading}
              >
                Refresh
              </button>
            </div>
          </div>

          {actionFeedback && <div className="settings-notice" role="status">{actionFeedback}</div>}
          {actionError && <div className="settings-error" role="alert" data-testid="admin-support-action-error">{actionError}</div>}
          {requestsError && <div className="settings-error" role="alert">{requestsError}</div>}

          {requestsLoading ? (
            <LoadingState what="support requests" inline />
          ) : requests.length === 0 ? (
            <EmptyState
              title="No support requests yet."
              hint="Requests submitted from Ask admin or authorized agents appear here with their scrubbed diagnostic bundles."
              compact
            />
          ) : (
            <div className="admin-support-request-list">
              {requests.map((item) => {
                const isSelected = activeRequestId === item.id
                return (
                  <div
                    key={item.id}
                    className={`admin-support-request-card${isSelected ? ' selected' : ''}`}
                    data-testid={`support-request-row-${item.id}`}
                  >
                    <div>
                      <strong>{item.title}</strong>
                      <div className="admin-support-request-meta">
                        <span className="ux-type-chip">{item.category}</span>
                        <span className={`ux-type-chip${item.severity === 'blocking' ? ' ux-type-chip--changed' : ''}`}>
                          {item.severity}
                        </span>
                        <span className="ux-type-chip ux-type-chip--accent">{item.status}</span>
                        <span>Teams: {item.delivery_status}</span>
                        <span>· {item.reporter_display_name || item.reporter_subject}</span>
                        <span>· {formatShortTimestamp(item.created_at)}</span>
                        {item.status_updated_by && (
                          <span>
                            · {item.status} by {item.status_updated_by}
                            {item.status_updated_at ? ` (${formatShortTimestamp(item.status_updated_at)})` : ''}
                          </span>
                        )}
                      </div>
                    </div>
                    <div className="settings-inline-actions">
                      {canRetryDelivery(item) && (
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          disabled={actionBusy}
                          onClick={() => void retryDelivery(item.id)}
                        >
                          Retry delivery
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() => selectRequest(isSelected ? undefined : item.id)}
                      >
                        {isSelected ? 'Hide bundle' : 'Inspect bundle'}
                      </button>
                    </div>
                  </div>
                )
              })}
            </div>
          )}

          {activeRequestId && (
            <div className="admin-support-inspector" data-testid="admin-support-inspector">
              {detailLoading ? (
                <LoadingState what="diagnostic bundle" inline />
              ) : detailError ? (
                <div className="settings-error" role="alert">{detailError}</div>
              ) : detail ? (
                <>
                  <div className="admin-support-inspector-header">
                    <div>
                      <h3 ref={inspectorHeadingRef} tabIndex={-1} style={{ margin: 0 }}>
                        {detail.request.title}
                      </h3>
                      <div className="admin-support-request-meta">
                        <code>{detail.request.id}</code>
                        <span className="ux-type-chip ux-type-chip--accent">{detail.request.status}</span>
                        <span>Teams delivery: {detail.request.delivery_status} ({detail.request.delivery_attempts} attempt{detail.request.delivery_attempts === 1 ? '' : 's'})</span>
                        {detail.request.delivery_error && (
                          <span>· Error: {detail.request.delivery_error}</span>
                        )}
                      </div>
                    </div>
                    <div className="settings-inline-actions">
                      {detail.request.status === 'open' && (
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          disabled={actionBusy}
                          onClick={() => void transitionStatus(detail.request, 'acknowledged')}
                        >
                          Mark acknowledged
                        </button>
                      )}
                      {(detail.request.status === 'open' || detail.request.status === 'acknowledged') && (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={actionBusy}
                          onClick={() => void transitionStatus(detail.request, 'resolved')}
                        >
                          Mark resolved
                        </button>
                      )}
                      {detail.request.status === 'resolved' && (
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          disabled={actionBusy}
                          onClick={() => void transitionStatus(detail.request, 'open')}
                        >
                          Reopen
                        </button>
                      )}
                      {canRetryDelivery(detail.request) && (
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          disabled={actionBusy}
                          onClick={() => void retryDelivery(detail.request.id)}
                        >
                          Retry delivery
                        </button>
                      )}
                      {detail.diagnostic_bundle && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          onClick={() => void copyBundleJSON()}
                        >
                          Copy bundle JSON
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() => selectRequest(undefined)}
                      >
                        Close
                      </button>
                    </div>
                  </div>

                  {copyFeedback && <div className="settings-notice" role="status">{copyFeedback}</div>}

                  <div className="admin-support-inspector-section">
                    <h4>Reporter &amp; description</h4>
                    <div className="setting-desc">
                      <strong>Reporter:</strong> {detail.request.reporter_display_name || detail.request.reporter_subject}
                      {detail.request.reporter_email ? ` (${detail.request.reporter_email})` : ''}
                      {detail.request.reporter_contact_note ? ` · Contact: ${detail.request.reporter_contact_note}` : ''}
                      {' '}· Source: <code>{detail.request.source}</code>
                    </div>
                    <pre className="admin-support-inspector-pre">{detail.request.description}</pre>
                  </div>

                  {detail.diagnostic_bundle && (
                    <>
                      <div className="admin-support-inspector-section">
                        <h4>Verified server context &amp; scrubbed runtime diagnostics</h4>
                        <pre className="admin-support-inspector-pre">
                          {JSON.stringify(
                            {
                              app_build: detail.diagnostic_bundle.app_build,
                              reporter: detail.diagnostic_bundle.reporter,
                              verified_context: detail.diagnostic_bundle.verified_context,
                              run_diagnostics: detail.diagnostic_bundle.run_diagnostics,
                              replay_diagnostics: detail.diagnostic_bundle.replay_diagnostics,
                              truncation_notes: detail.diagnostic_bundle.truncation_notes,
                            },
                            null,
                            2,
                          )}
                        </pre>
                      </div>

                      <div className="admin-support-inspector-section">
                        <h4>
                          <span>Browser &amp; session evidence</span>
                          <span className="ux-type-chip ux-type-chip--changed">Client-reported (unverified)</span>
                        </h4>
                        <span className="setting-desc">
                          {detail.diagnostic_bundle.client_reported.trust_notice}
                        </span>
                        <pre className="admin-support-inspector-pre">
                          {JSON.stringify(detail.diagnostic_bundle.client_reported, null, 2)}
                        </pre>
                      </div>
                    </>
                  )}
                </>
              ) : null}
            </div>
          )}
        </div>
      )}
    </div>
  )
}
