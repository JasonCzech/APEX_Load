import { useId, useMemo, useRef, useState } from 'react'

import { useAIAgentApi } from '../hooks/api/useAIAgentApi'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { AIAgentTestConnectionResponse, DashboardAIAgentSettings } from '../types/settings'
import { getErrorMessage } from '../utils/errorUtils'
import { confirmAction } from './ux/confirmAction'
import {
  AI_AGENT_DEFAULT_BASE_URLS,
  defaultAIAgentBaseUrlForProvider,
  normalizeAIAgentProviderId,
} from './settingsPageModel'

type AIAgentIntegrationPanelProps = {
  value: DashboardAIAgentSettings
  onChange: (next: DashboardAIAgentSettings) => void
  onCredentialsChanged?: (hasStoredApiKey: boolean) => void
  hasUnsavedChanges?: boolean
  canEdit?: boolean
  /** Validation messages for a field key (ai_agent.base_url …), shown under it. */
  fieldIssues?: (field: string) => string[]
  onFieldBlur?: (field: string) => void
}

const KNOWN_AI_AGENT_DEFAULT_URLS = new Set<string>(Object.values(AI_AGENT_DEFAULT_BASE_URLS))

export default function AIAgentIntegrationPanel({
  value,
  onChange,
  onCredentialsChanged,
  hasUnsavedChanges = false,
  canEdit = true,
  fieldIssues,
  onFieldBlur,
}: AIAgentIntegrationPanelProps) {
  const idPrefix = useId()
  const domId = (name: string) => `${idPrefix}-${name}`
  const descId = (name: string) => `${domId(name)}-desc`
  const field = (key: string, defaultDescId?: string) => {
    const messages = fieldIssues?.(key) || []
    return {
      props: {
        'aria-invalid': messages.length > 0 ? (true as const) : undefined,
        'aria-describedby': messages.length ? `settings-issue-${key}` : defaultDescId,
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

  const providerField = field('ai_agent.provider', descId('provider'))
  const baseURLField = field('ai_agent.base_url', descId('base-url'))
  const modelField = field('ai_agent.model', descId('model'))
  const envVarField = field('ai_agent.api_key_env_var', descId('api-key-env'))
  const caCertField = field('ai_agent.ca_cert_file', descId('ca-cert-file'))
  const timeoutField = field('ai_agent.timeout_seconds', descId('timeout'))
  const maxTokensField = field('ai_agent.max_tokens', descId('max-tokens'))
  const temperatureField = field('ai_agent.temperature', descId('temperature'))
  const systemPromptField = field('ai_agent.system_prompt', descId('system-prompt'))

  const aiAgentApi = useAIAgentApi()
  const [apiKeyInput, setApiKeyInput] = useState('')
  const [savingKey, setSavingKey] = useState(false)
  const [deletingKey, setDeletingKey] = useState(false)
  const [credMessage, setCredMessage] = useState('')
  const [credError, setCredError] = useState('')
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<AIAgentTestConnectionResponse | null>(null)
  const [testError, setTestError] = useState('')

  const update = (patch: Partial<DashboardAIAgentSettings>) => {
    setTestResult(null)
    setTestError('')
    setCredMessage('')
    setCredError('')
    onChange({ ...value, ...patch })
  }

  const notifyCredentialsChanged = (hasStoredKey: boolean) => {
    if (onCredentialsChanged) {
      onCredentialsChanged(hasStoredKey)
    } else {
      onChange({ ...value, has_stored_api_key: hasStoredKey })
    }
  }

  const keyStorageUnavailable = value.key_storage_available === false

  const saveAPIKey = async (): Promise<boolean> => {
    const trimmed = apiKeyInput.trim()
    if (!trimmed || !canEdit || keyStorageUnavailable || hasUnsavedChanges) return false
    setSavingKey(true)
    setCredMessage('')
    setCredError('')
    setTestResult(null)
    setTestError('')
    try {
      const response = await aiAgentApi.putAIAgentCredentials(trimmed)
      setApiKeyInput('')
      notifyCredentialsChanged(response.has_stored_api_key)
      setCredMessage('Stored API key saved.')
      return true
    } catch (error) {
      setCredError(getErrorMessage(error, 'Failed to save API key'))
      return false
    } finally {
      setSavingKey(false)
    }
  }

  const removeAPIKey = async () => {
    const confirmed = await confirmAction(
      'Remove the stored API key for the AI agent? Active guidance falls back to any configured controller environment variable.',
      { title: 'Remove stored API key', confirmLabel: 'Remove key', destructive: true },
    )
    if (!confirmed) return
    setDeletingKey(true)
    setCredMessage('')
    setCredError('')
    setTestResult(null)
    setTestError('')
    try {
      const response = await aiAgentApi.deleteAIAgentCredentials()
      notifyCredentialsChanged(response.has_stored_api_key)
      setCredMessage('Stored API key removed.')
    } catch (error) {
      setCredError(getErrorMessage(error, 'Failed to remove stored API key'))
    } finally {
      setDeletingKey(false)
    }
  }

  const apiKeyDirty = Boolean(canEdit && !keyStorageUnavailable && apiKeyInput.trim())
  const canSaveApiKey = Boolean(apiKeyDirty && !hasUnsavedChanges)
  const keyGuardState = useRef({ dirty: apiKeyDirty, save: saveAPIKey, discard: () => setApiKeyInput('') })
  keyGuardState.current = { dirty: apiKeyDirty, save: saveAPIKey, discard: () => setApiKeyInput('') }
  const keyGuard = useMemo<NavigationGuard>(() => ({
    id: 'ai-agent-api-key-draft',
    label: 'AI agent API key draft',
    isDirty: () => keyGuardState.current.dirty,
    save: () => keyGuardState.current.save(),
    discard: () => keyGuardState.current.discard(),
    canSave: canSaveApiKey,
  }), [canSaveApiKey])
  useNavigationGuard(keyGuard, apiKeyDirty)

  const testConnection = async () => {
    setTesting(true)
    setTestError('')
    setTestResult(null)
    try {
      setTestResult(await aiAgentApi.testAIAgentConnection())
    } catch (error) {
      setTestError(getErrorMessage(error, 'Connection test failed'))
    } finally {
      setTesting(false)
    }
  }

  const storedKeySummary = value.has_stored_api_key
    ? 'Stored API key configured (encrypted at rest and bound to the saved provider and base URL).'
    : keyStorageUnavailable
      ? 'Key storage unavailable on controller; set APEXLOAD_WRAPPING_MASTER_KEY or use an APEXLOAD_* environment variable.'
      : 'No stored API key configured.'

  const normalizedProvider = normalizeAIAgentProviderId(value.provider)
  const defaultBaseUrlForCurrent = defaultAIAgentBaseUrlForProvider(normalizedProvider)
  const maxTemperature = normalizedProvider === 'anthropic' ? 1 : 2

  const handleProviderChange = (nextProvider: string) => {
    const trimmedBaseUrl = (value.base_url ?? '').trim().replace(/\/+$/, '')
    const shouldSwitchBaseUrl = trimmedBaseUrl === '' || KNOWN_AI_AGENT_DEFAULT_URLS.has(trimmedBaseUrl)
    const nextMaxTemperature = normalizeAIAgentProviderId(nextProvider) === 'anthropic' ? 1 : 2
    if (
      value.temperature !== undefined
      && (!Number.isFinite(value.temperature) || value.temperature < 0 || value.temperature > nextMaxTemperature)
    ) {
      onFieldBlur?.('ai_agent.temperature')
    }
    update({
      provider: nextProvider,
      ...(shouldSwitchBaseUrl ? { base_url: defaultAIAgentBaseUrlForProvider(nextProvider) } : {}),
    })
  }

  return (
    <div className="settings-subsection">
      <div className="settings-manager-summary">
        <div>
          <span className="setting-label">AI agent</span>
          <span className="setting-desc">
            Connect an OpenAI-compatible, Anthropic, or Google Gemini endpoint for advisory Script editor Author and Debug guidance and opt-in setting proposals.
          </span>
        </div>
        <strong>{value.enabled ? 'Enabled' : 'Disabled'}</strong>
      </div>

      <div className="setting-row" data-setting-field="ai_agent.enabled">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('enabled')}>Enable AI agent</label>
          <span id={descId('enabled')} className="setting-desc">Makes the Agent companion tab interactive across Script editor Author and Debug surfaces for authorized project editors.</span>
        </div>
        <label className="settings-checkbox-label">
          <input
            id={domId('enabled')}
            aria-describedby={descId('enabled')}
            type="checkbox"
            aria-label="Enable AI agent"
            checked={value.enabled}
            disabled={!canEdit}
            onChange={event => update({ enabled: event.target.checked })}
          />
          <span>Enabled</span>
        </label>
      </div>

      <div className="setting-row" data-setting-field="ai_agent.provider">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('provider')}>Provider</label>
          <span id={descId('provider')} className="setting-desc">Wire protocol used when calling the configured model endpoint.</span>
        </div>
        <select
          id={domId('provider')}
          {...providerField.props}
          className="settings-select"
          aria-label="AI agent provider"
          value={normalizedProvider}
          disabled={!canEdit}
          onChange={event => handleProviderChange(event.target.value)}
        >
          <option value="openai_compatible">OpenAI-compatible REST API</option>
          <option value="anthropic">Anthropic Messages API</option>
          <option value="gemini">Google Gemini API</option>
        </select>
        {providerField.issues}
      </div>

      <div className="setting-row" data-setting-field="ai_agent.base_url">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('base-url')}>Base URL</label>
          <span id={descId('base-url')} className="setting-desc">Root API URL (before /chat/completions, /messages, or :generateContent). Cross-origin redirects and egress proxies are disabled.</span>
        </div>
        <input
          id={domId('base-url')}
          {...baseURLField.props}
          className="settings-input cell-mono"
          aria-label="AI agent base URL"
          value={value.base_url ?? ''}
          disabled={!canEdit}
          onChange={event => update({ base_url: event.target.value })}
          placeholder={defaultBaseUrlForCurrent}
        />
        {baseURLField.issues}
      </div>

      <div className="setting-row" data-setting-field="ai_agent.model">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('model')}>Model</label>
          <span id={descId('model')} className="setting-desc">Model identifier forwarded in chat completion requests.</span>
        </div>
        <input
          id={domId('model')}
          {...modelField.props}
          className="settings-input cell-mono"
          aria-label="AI agent model"
          value={value.model || ''}
          disabled={!canEdit}
          onChange={event => update({ model: event.target.value })}
          placeholder="gpt-4o-mini"
        />
        {modelField.issues}
      </div>

      <div className="setting-row" data-setting-field="ai_agent.api_key_env_var">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('api-key-env')}>API key environment variable</label>
          <span id={descId('api-key-env')} className="setting-desc">
            {value.has_env_api_key
              ? 'Detected in controller environment. A stored API key below takes precedence when configured.'
              : 'Optional controller environment variable starting with APEXLOAD_. Stored API key takes precedence when configured.'}
          </span>
        </div>
        <input
          id={domId('api-key-env')}
          type="text"
          autoComplete="off"
          spellCheck={false}
          {...envVarField.props}
          className="settings-input cell-mono"
          aria-label="AI agent API key environment variable"
          value={value.api_key_env_var || ''}
          disabled={!canEdit}
          onChange={event => update({ api_key_env_var: event.target.value })}
          placeholder="APEXLOAD_AI_AGENT_API_KEY"
        />
        {envVarField.issues}
      </div>

      <div className="setting-row" data-setting-field="ai_agent.stored_api_key">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('stored-api-key')}>Stored API key</label>
          <span id={descId('stored-api-key')} className="setting-desc">
            {storedKeySummary}
            {hasUnsavedChanges && !keyStorageUnavailable
              ? ' Save pending settings first before storing a new key so encryption binds to the saved provider and base URL.'
              : ''}
          </span>
        </div>
        <div className="settings-inline-actions">
          <input
            id={domId('stored-api-key')}
            aria-describedby={descId('stored-api-key')}
            type="password"
            autoComplete="new-password"
            className="settings-input cell-mono"
            aria-label="AI agent stored API key"
            value={apiKeyInput}
            disabled={!canEdit || savingKey || deletingKey || keyStorageUnavailable}
            onChange={event => setApiKeyInput(event.target.value)}
            placeholder={value.has_stored_api_key ? 'Enter new key to replace stored key' : 'sk-...'}
          />
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void saveAPIKey()}
            disabled={!canEdit || savingKey || deletingKey || !apiKeyInput.trim() || keyStorageUnavailable || hasUnsavedChanges}
          >
            {savingKey ? 'Saving…' : 'Save API key'}
          </button>
          {value.has_stored_api_key && (
            <button
              type="button"
              className="btn btn-danger-outline btn-sm"
              onClick={() => void removeAPIKey()}
              disabled={!canEdit || savingKey || deletingKey || keyStorageUnavailable}
            >
              {deletingKey ? 'Removing…' : 'Remove key'}
            </button>
          )}
        </div>
      </div>
      {credError && <div className="settings-inline-error" role="alert">{credError}</div>}
      {credMessage && <div className="settings-notice" role="status">{credMessage}</div>}

      <div className="setting-row" data-setting-field="ai_agent.ca_cert_file">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('ca-cert-file')}>CA certificate file</label>
          <span id={descId('ca-cert-file')} className="setting-desc">Optional PEM bundle path on the controller for private HTTPS model gateways.</span>
        </div>
        <input
          id={domId('ca-cert-file')}
          {...caCertField.props}
          className="settings-input cell-mono"
          aria-label="AI agent CA certificate file"
          value={value.ca_cert_file || ''}
          disabled={!canEdit}
          onChange={event => update({ ca_cert_file: event.target.value })}
          placeholder="/etc/apexload/certs/llm-ca.pem"
        />
        {caCertField.issues}
      </div>

      <div className="setting-row" data-setting-field="ai_agent.timeout_seconds">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('timeout')}>Timeout (seconds)</label>
          <span id={descId('timeout')} className="setting-desc">Maximum wait per model call (1–120 seconds).</span>
        </div>
        <input
          id={domId('timeout')}
          {...timeoutField.props}
          className="settings-input settings-input-number"
          aria-label="AI agent timeout seconds"
          type="number"
          min={1}
          max={120}
          step={1}
          value={value.timeout_seconds ?? ''}
          placeholder="30"
          disabled={!canEdit}
          onChange={event => {
            const raw = event.target.value
            update({ timeout_seconds: raw === '' ? undefined : Number(raw) })
          }}
        />
        {timeoutField.issues}
      </div>

      <div className="setting-row" data-setting-field="ai_agent.max_tokens">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('max-tokens')}>Max tokens</label>
          <span id={descId('max-tokens')} className="setting-desc">Completion token budget per response (64–8192). Increase if reasoning models hit length limits.</span>
        </div>
        <input
          id={domId('max-tokens')}
          {...maxTokensField.props}
          className="settings-input settings-input-number"
          aria-label="AI agent max tokens"
          type="number"
          min={64}
          max={8192}
          step={1}
          value={value.max_tokens ?? ''}
          placeholder="2048"
          disabled={!canEdit}
          onChange={event => {
            const raw = event.target.value
            update({ max_tokens: raw === '' ? undefined : Number(raw) })
          }}
        />
        {maxTokensField.issues}
      </div>

      <div className="setting-row" data-setting-field="ai_agent.temperature">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('temperature')}>Temperature</label>
          <span id={descId('temperature')} className="setting-desc">Optional sampling temperature (0–{maxTemperature}). Leave blank to omit and use the provider default.</span>
        </div>
        <input
          id={domId('temperature')}
          {...temperatureField.props}
          className="settings-input settings-input-number"
          aria-label="AI agent temperature"
          type="number"
          min={0}
          max={maxTemperature}
          step={0.1}
          value={value.temperature ?? ''}
          placeholder="Provider default"
          disabled={!canEdit}
          onChange={event => {
            const raw = event.target.value
            update({ temperature: raw === '' ? undefined : Number(raw) })
          }}
        />
        {temperatureField.issues}
      </div>

      <div className="setting-row" data-setting-field="ai_agent.system_prompt">
        <div className="setting-info">
          <label className="setting-label" htmlFor={domId('system-prompt')}>Administrator system prompt</label>
          <span id={descId('system-prompt')} className="setting-desc">Optional instructions appended after built-in untrusted-context rules (up to 4000 characters).</span>
        </div>
        <textarea
          id={domId('system-prompt')}
          {...systemPromptField.props}
          rows={3}
          className="settings-input"
          aria-label="AI agent system prompt"
          value={value.system_prompt || ''}
          disabled={!canEdit}
          onChange={event => update({ system_prompt: event.target.value })}
          placeholder="Optional engineering standards or environment guidance"
        />
        {systemPromptField.issues}
      </div>

      <div className="settings-manager-summary">
        <div>
          <span className="setting-label">Outbound data sent to the model</span>
          <span className="setting-desc">
            Included: active workspace/tab, focused catalog and DSL keyword/template help, host-masked script config (&lt;host&gt; with schemes/ports preserved and header values marked [present]), selected step structure (type, name, method, masked target, extractor metadata, assertion counts), parameter and dataset schema names (without row or literal values), scrubbed debug step outcome/diagnosis metadata, and scrubbed validation warnings. Never sent: literal URLs or paths, request/response bodies, headers, cookies, dataset rows, parameter values, credentials, or environment variable values.
          </span>
        </div>
      </div>

      <div className="setting-row">
        <div className="setting-info">
          <span className="setting-label">Connection</span>
          <span className="setting-desc">Save settings and credentials first — the test uses the stored provider and API key.</span>
        </div>
        <div className="settings-inline-actions">
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void testConnection()}
            disabled={testing || !canEdit || hasUnsavedChanges}
          >
            {testing ? 'Testing…' : 'Test connection'}
          </button>
        </div>
      </div>
      {testError && <div className="settings-inline-error" role="alert">{testError}</div>}
      {testResult && (
        <div className="settings-manager-summary" data-testid="ai-agent-test-result">
          <div>
            <span className="setting-label">{testResult.ok ? 'Connection OK' : 'Connection failed'}</span>
            <span className="setting-desc">
              {testResult.ok
                ? `Model ${testResult.model || value.model || 'configured'} responded in ${testResult.latency_ms ?? 0} ms.`
                : testResult.error || 'Unknown error'}
            </span>
          </div>
        </div>
      )}
    </div>
  )
}
