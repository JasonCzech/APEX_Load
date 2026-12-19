import { type RunLogicBlock, type ScriptDefinition } from '../types/scripts'
import { runtimeConfigField, runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import { useState } from 'react'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import './runtime-settings/ScenarioOverrideFields.css'
import { CanonicalSubGroup } from './runtime-settings/CanonicalSubGroup'
import MillisecondsInput from './MillisecondsInput'
import { parseIntegerInput } from './runtimeFieldParsers'
import NetworkProfileRows from './runtimeTabs/NetworkProfileRows'
import ContentCheckRows from './runtimeTabs/ContentCheckRows'
import { ParsedDraftTextarea } from './ParsedDraftText'
import { effectiveNetworkSimulationMode, NETWORK_PRESET_OPTIONS } from './runtimeTabs/networkProfileModel'
import { CredentialField, KeyValueMapField, SelectField, UnsupportedStoredValue } from './RuntimeConfigFieldControls'
import { isSensitiveCredentialPreviewName } from './credentialPreviewPolicy'
import { isPasswordLikeFieldName } from './inspectorHeadersModel'
import { jmsProviderForProtocol } from './scriptEditorHelpers'
import { JMS_MESSAGE_VPN_HELP } from './runtime-settings/protocolOverrideFieldSpecs'
import { SOAP_PASSWORD_TYPE_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import {
  formatDFEChain,
  formatKeyValueLines,
  formatLineList,
  formatRuntimeDispositionLabel,
  formatScriptProtocolLabel,
  parseDFEChain,
  parseKeyValueLines,
  parseLineList,
  patchSOAPWSSecurity,
  setSOAPTimestampEnabled,
  setSOAPTimestampTTL,
  syncSOAPEnvelopeNamespace,
  type ImportedRuntimeDispositions,
  type ImportedRuntimeFileSections,
  type ImportedRuntimeSettingDisposition,
  type RuntimeSettingsSectionId,
} from './scriptEditorRuntimeSettingsModel'
import SoapInactiveBadge, { SoapNamespacesBodyModeBadge } from './runtime-settings/SoapInactiveBadge'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'

/**
 * Protocol-scoped Runtime Settings sections, split out of ScriptRuntimeSettingsView
 * so that single render function is not the only place a protocol panel can live.
 * Each component owns one collapsible section and nothing else: it reads the draft
 * script, reports which section is open, and writes through onUpdateField. The
 * caller keeps the protocol guard (isSoapScript, isJavaHttpScript, ...) so the nav
 * and the detail pane stay driven by one capability lookup.
 */

const STREAMING_BUFFER_FIELD = runtimeConfigField('config.web_runtime.streaming.buffer_size_seconds')

export interface RuntimeSettingsSectionProps {
  script: ScriptDefinition
  sectionIsActive: (section: RuntimeSettingsSectionId) => boolean
  onSelectSection: (section: RuntimeSettingsSectionId) => void
  onUpdateField: (path: string, value: unknown) => void
}

export function SoapRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const [newNamespacePrefix, setNewNamespacePrefix] = useState('')
  const [newNamespaceUri, setNewNamespaceUri] = useState('')

  const namespaceEntries = Object.entries(script.config.soap?.namespaces || {})
  // A prefix edit that would be empty or collide with another row stays local
  // (shown with an inline error) instead of rewriting the map, so no namespace
  // is overwritten and no empty prefix is stored. Rows are keyed by position,
  // so renaming a prefix keeps the row (and its focus) in place.
  const [prefixDrafts, setPrefixDrafts] = useState<Record<number, string>>({})
  const prefixError = (index: number, prefix: string): string | undefined => {
    const trimmed = prefix.trim()
    if (!trimmed) return 'A namespace prefix is required.'
    if (namespaceEntries.some(([key], position) => position !== index && key === trimmed)) return `Prefix "${trimmed}" is already used.`
    return undefined
  }
  const newPrefixTaken = namespaceEntries.some(([key]) => key === newNamespacePrefix.trim())

  const addSoapNamespace = () => {
    const key = newNamespacePrefix.trim()
    if (!key || newPrefixTaken) return
    updateField('config.soap', {
      ...(script.config.soap || {}),
      namespaces: {
        ...(script.config.soap?.namespaces || {}),
        [key]: newNamespaceUri.trim(),
      },
    })
    setNewNamespacePrefix('')
    setNewNamespaceUri('')
  }

  /** Rewrites the map in its order, with row `index` set to prefix/uri. */
  const replaceSoapNamespace = (index: number, prefix: string, uri: string) => {
    const namespaces: Record<string, string> = {}
    namespaceEntries.forEach(([key, value], position) => {
      if (position === index) namespaces[prefix] = uri
      else namespaces[key] = value
    })
    updateField('config.soap', { ...(script.config.soap || {}), namespaces })
  }
  const editSoapNamespacePrefix = (index: number, prefix: string, uri: string) => {
    if (prefixError(index, prefix)) {
      setPrefixDrafts(current => ({ ...current, [index]: prefix }))
      return
    }
    setPrefixDrafts(current => ({ ...current, [index]: prefix }))
    replaceSoapNamespace(index, prefix.trim(), uri)
  }
  const leaveSoapNamespacePrefix = (index: number) => setPrefixDrafts(current => {
    if (!(index in current) || prefixError(index, current[index])) return current
    const rest = { ...current }
    delete rest[index]
    return rest
  })

  const wsSecurity = script.config.soap?.ws_security
  const token = wsSecurity?.username_token
  const timestamp = wsSecurity?.timestamp
  const updateTokenField = (field: 'username' | 'password' | 'password_type' | 'nonce' | 'created', value: string | boolean) =>
    updateField('config.soap.ws_security', patchSOAPWSSecurity(wsSecurity, `username_token.${field}`, value))

  const removeSoapNamespace = (index: number) => {
    setPrefixDrafts({})
    updateField('config.soap', { ...(script.config.soap || {}), namespaces: Object.fromEntries(namespaceEntries.filter((_, position) => position !== index)) })
  }

  return (
    <div className={`settings-section ${runtimeSectionIsActive('soap') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('soap')} onClick={() => selectRuntimeSettingsSection('soap')}>
        <RuntimeSectionIcon section="soap" />
        <span className="section-label">SOAP settings</span>
        <span className="section-summary">
          {token?.username
            ? 'WS-Security configured'
            : script.config.soap?.version || '1.1'}
        </span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('soap') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('soap') && (
        <div className="section-body">
          <CanonicalSubGroup group="protocol_behavior_session">
          <div className="settings-sub-group">
            <h5>Envelope</h5>
            <div className="form-grid">
              <label data-catalog-path="config.soap.version">
                <span>{runtimeConfigFieldDisplayLabel('config.soap.version')}</span>
                <select value={script.config.soap?.version || '1.1'} onChange={e => updateField('config.soap', {
                  ...(script.config.soap || {}),
                  version: e.target.value,
                  namespaces: syncSOAPEnvelopeNamespace(
                    e.target.value,
                    script.config.soap?.namespaces,
                    script.config.soap?.version,
                  ),
                })}>
                  <option value="1.1">SOAP 1.1</option>
                  <option value="1.2">SOAP 1.2</option>
                </select>
              </label>
              <div className="runtime-checkbox-list">
                <label data-catalog-path="config.soap.fault_handling.fail_on_fault" className="checkbox-label">
                  <input type="checkbox" checked={Boolean(script.config.soap?.fault_handling?.fail_on_fault)} onChange={e => updateField('config.soap.fault_handling.fail_on_fault', e.target.checked)} />
                  <span>{runtimeConfigFieldDisplayLabel('config.soap.fault_handling.fail_on_fault')}</span>
                </label>
              </div>
            </div>
          </div>

          <div className="settings-sub-group" data-catalog-path="config.soap.namespaces">
            <div className="sub-header">
              <h4>Namespaces</h4>
              <SoapNamespacesBodyModeBadge />
            </div>
            {namespaceEntries.map(([key, value], index) => {
              const draft = prefixDrafts[index]
              const error = draft === undefined ? undefined : prefixError(index, draft)
              const errorId = `soap-namespace-prefix-error-${index}`
              return (
                <div key={`soap-namespace-${index}`} className="kv-row" data-testid="soap-namespace-row">
                  <input
                    className="kv-key"
                    aria-label={`Namespace ${index + 1} prefix`}
                    aria-invalid={error ? true : undefined}
                    aria-describedby={error ? errorId : undefined}
                    value={draft !== undefined && (error || draft.trim() === key) ? draft : key}
                    onChange={e => editSoapNamespacePrefix(index, e.target.value, value)}
                    onBlur={() => leaveSoapNamespacePrefix(index)}
                    placeholder="Prefix"
                  />
                  <input className="kv-val" aria-label={`Namespace ${index + 1} URI`} value={value} onChange={e => replaceSoapNamespace(index, key, e.target.value)} placeholder="Namespace URI" />
                  <button type="button" className="btn-icon danger" aria-label={`Remove namespace ${key || index + 1}`} onClick={() => removeSoapNamespace(index)}>✕</button>
                  {error && <small id={errorId} className="form-error" role="alert">{error}</small>}
                </div>
              )
            })}
            <div className="kv-row" data-testid="soap-namespace-add-row">
              <input
                className="kv-key"
                aria-label="Namespace prefix"
                placeholder="Namespace prefix"
                value={newNamespacePrefix}
                onChange={e => setNewNamespacePrefix(e.target.value)}
              />
              <input
                className="kv-val"
                aria-label="Namespace URI"
                placeholder="Namespace URI"
                value={newNamespaceUri}
                onChange={e => setNewNamespaceUri(e.target.value)}
              />
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                disabled={!newNamespacePrefix.trim() || newPrefixTaken}
                aria-describedby={newPrefixTaken ? 'soap-namespace-new-prefix-error' : undefined}
                onClick={addSoapNamespace}
              >
                Add namespace
              </button>
              {newPrefixTaken && <small id="soap-namespace-new-prefix-error" className="form-error" role="alert">{`Prefix "${newNamespacePrefix.trim()}" is already used.`}</small>}
            </div>
          </div>
          </CanonicalSubGroup>

          <CanonicalSubGroup group="security_proxy_auth">
          <div className="settings-sub-group">
            <h5>WS-Security UsernameToken</h5>
            <div className="form-grid">
              <label data-catalog-path="config.soap.ws_security.username_token.username">
                <span>{runtimeConfigFieldDisplayLabel('config.soap.ws_security.username_token.username')}</span>
                <input value={token?.username || ''} onChange={e => updateTokenField('username', e.target.value)} placeholder="service-user" />
              </label>
              <label data-catalog-path="config.soap.ws_security.username_token.password">
                <span>{runtimeConfigFieldDisplayLabel('config.soap.ws_security.username_token.password')}</span>
                <input aria-label={runtimeConfigFieldDisplayLabel('config.soap.ws_security.username_token.password')} type="text" autoComplete="off" spellCheck={false} value={token?.password || ''} onChange={e => updateTokenField('password', e.target.value)} placeholder="{{secret.SOAP_WSSE_PASSWORD}}" />
              </label>
              <label data-catalog-path="config.soap.ws_security.username_token.password_type">
                <span>{runtimeConfigFieldDisplayLabel('config.soap.ws_security.username_token.password_type')}</span>
                <select value={token?.password_type || 'text'} onChange={e => updateTokenField('password_type', e.target.value)}>
                  {SOAP_PASSWORD_TYPE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                </select>
              </label>
              <div className="runtime-checkbox-list">
                <label data-catalog-path="config.soap.ws_security.username_token.nonce" className="checkbox-label">
                  <input type="checkbox" checked={token?.nonce || false} onChange={e => updateTokenField('nonce', e.target.checked)} />
                  <span>{runtimeConfigFieldDisplayLabel('config.soap.ws_security.username_token.nonce')}</span>
                </label>
                <label data-catalog-path="config.soap.ws_security.username_token.created" className="checkbox-label">
                  <input type="checkbox" checked={token?.created || false} onChange={e => updateTokenField('created', e.target.checked)} />
                  <span>{runtimeConfigFieldDisplayLabel('config.soap.ws_security.username_token.created')}</span>
                </label>
              </div>
            </div>
          </div>

          <div className="settings-sub-group">
            <h5>WS-Security timestamp</h5>
            <div className="form-grid">
              <div className="runtime-checkbox-list">
                <label className="checkbox-label" data-catalog-path="config.soap.ws_security.timestamp">
                  <input
                    type="checkbox"
                    checked={timestamp !== undefined}
                    onChange={e => updateField('config.soap.ws_security', setSOAPTimestampEnabled(wsSecurity, e.target.checked))}
                  />
                  <span>Send WS-Security timestamp</span>
                </label>
              </div>
              {timestamp !== undefined && (
                <label data-catalog-path="config.soap.ws_security.timestamp.ttl_seconds">
                  <span>{runtimeConfigFieldDisplayLabel('config.soap.ws_security.timestamp.ttl_seconds')}</span>
                  <input
                    type="number"
                    min="1"
                    aria-label="Timestamp TTL (seconds)"
                    value={timestamp.ttl_seconds ?? ''}
                    placeholder="300 (default)"
                    onChange={e => updateField('config.soap.ws_security', setSOAPTimestampTTL(wsSecurity, e.target.value === '' ? undefined : Number(e.target.value)))}
                  />
                </label>
              )}
            </div>
            <p className="form-hint">
              {timestamp === undefined
                ? 'No wsu:Timestamp header is sent.'
                : `Every request carries a wsu:Timestamp expiring after ${timestamp.ttl_seconds && timestamp.ttl_seconds > 0 ? `${timestamp.ttl_seconds} s` : '300 s (5 min), the default'}.`}
            </p>
          </div>
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}

/**
 * Java over HTTP runtime settings. Only the fields the embedded MVP validator
 * (pkg/dsl/catalog_java_http_validation.go) accepts are editable: codec
 * java_serialized_object_base64, helper mode embedded, body encoding base64,
 * Content-Type, Accept, response mapping and preserve_binary_result. A stored
 * object schema, request mapping or extractor type fails validation, so it is
 * shown with a way to remove it instead of an editor that invites more.
 */
export function JavaHTTPRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const javaHTTP = script.config.java_http

  const updateResponseMapping = (responseMapping: Record<string, string> | undefined) => {
    const next = { ...(javaHTTP || {}) }
    if (responseMapping) next.response_mapping = responseMapping
    else delete next.response_mapping
    updateField('config.java_http', next)
  }

  const clearUnsupported = (field: 'object_schema' | 'request_mapping' | 'extractor_type') => {
    const next = { ...(javaHTTP || {}) }
    delete next[field]
    updateField('config.java_http', next)
  }
  const requestMappingKeys = Object.keys(javaHTTP?.request_mapping || {})

  return (
    <div className={`settings-section ${runtimeSectionIsActive('java_http') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('java_http')} onClick={() => selectRuntimeSettingsSection('java_http')}>
        <RuntimeSectionIcon section="java_http" />
        <span className="section-label">Java over HTTP settings</span>
        <span className="section-summary">{`${javaHTTP?.codec || 'java_serialized_object_base64'} · ${javaHTTP?.helper_mode || 'embedded'}`}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('java_http') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('java_http') && (
        <div className="section-body">
          <CanonicalSubGroup group="protocol_behavior_session">
          <div className="settings-sub-group">
            <h5>Codec</h5>
            <div className="form-grid">
              <SelectField label="Wire format" path="config.java_http.codec" value={javaHTTP?.codec} unsetLabel="Choose a codec (required)" onChange={value => updateField('config.java_http.codec', value)} />
              <SelectField label="Helper mode" path="config.java_http.helper_mode" value={javaHTTP?.helper_mode} defaultValue="embedded" onChange={value => updateField('config.java_http.helper_mode', value)} />
              <SelectField label="Body encoding" path="config.java_http.body_encoding" value={javaHTTP?.body_encoding} defaultValue="base64" onChange={value => updateField('config.java_http.body_encoding', value)} />
            </div>
          </div>

          <div className="settings-sub-group">
            <h5>Transport defaults</h5>
            <div className="form-grid">
              <label data-catalog-path="config.java_http.content_type">
                <span>Content-Type</span>
                <input value={javaHTTP?.content_type || ''} onChange={e => updateField('config.java_http.content_type', e.target.value)} placeholder="application/x-java-serialized-object" />
              </label>
              <label data-catalog-path="config.java_http.accept">
                <span>Accept</span>
                <input value={javaHTTP?.accept || ''} onChange={e => updateField('config.java_http.accept', e.target.value)} placeholder="application/x-java-serialized-object" />
              </label>
              <label className="checkbox-label" data-catalog-path="config.java_http.preserve_binary_result">
                {/* Unset is off at run time: the engine preserves binary results only when this is true. */}
                <input type="checkbox" checked={javaHTTP?.preserve_binary_result ?? false} onChange={e => updateField('config.java_http.preserve_binary_result', e.target.checked)} />
                <span>Preserve binary responses as base64 text</span>
              </label>
              {javaHTTP?.object_schema?.trim() && (
                <UnsupportedStoredValue label="Object schema" path="config.java_http.object_schema" value={javaHTTP.object_schema}
                  reason="Embedded Java over HTTP does not support an object schema, so validation fails until it is removed." onClear={() => clearUnsupported('object_schema')} />
              )}
              {javaHTTP?.extractor_type?.trim() && (
                <UnsupportedStoredValue label="Extractor type" path="config.java_http.extractor_type" value={javaHTTP.extractor_type}
                  reason="Embedded Java over HTTP does not support a default extractor type, so validation fails until it is removed." onClear={() => clearUnsupported('extractor_type')} />
              )}
              {requestMappingKeys.length > 0 && (
                <UnsupportedStoredValue label="Request mapping" path="config.java_http.request_mapping" value={requestMappingKeys.join(', ')}
                  reason="Embedded Java over HTTP sends opaque base64 payloads and does not support request mapping, so validation fails until it is removed." onClear={() => clearUnsupported('request_mapping')} />
              )}
            </div>
          </div>

          <KeyValueMapField
            label="Response mapping"
            path="config.java_http.response_mapping"
            value={javaHTTP?.response_mapping}
            keyPlaceholder="variable name"
            valuePlaceholder="regular expression (first capture group)"
            addLabel="Add mapping"
            hint="Each entry stores the first capture group (or the whole match) of the regular expression, evaluated over the raw response body, in the named replay variable."
            onChange={updateResponseMapping}
          />
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}

/**
 * The JMS section (Solace, IBM MQ, Azure Service Bus): broker connection,
 * TLS, destination defaults and connection properties. Every field writes the
 * whole config.jms block through one patch that keeps the provider the
 * protocol names.
 */
export function JmsRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const jmsProvider = jmsProviderForProtocol(script.protocol)
  const patchJms = (patch: Partial<NonNullable<ScriptDefinition['config']['jms']>>) => {
    onUpdateField('config.jms', { ...script.config.jms, provider: jmsProvider || script.config.jms?.provider, ...patch })
  }
  return (
    <div className={`settings-section ${sectionIsActive('jms') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={sectionIsActive('jms')} onClick={() => onSelectSection('jms')}>
        <RuntimeSectionIcon section="jms" />
        <span className="section-label">{formatScriptProtocolLabel(script.protocol)}</span>
        <span className="section-summary">
          {script.config.jms?.mock ? 'Mock broker' : script.config.jms?.broker_url ? 'Broker configured' : 'Not configured'}
        </span>
        <span className="chevron" aria-hidden="true">{sectionIsActive('jms') ? '▾' : '▸'}</span>
      </button>
      {sectionIsActive('jms') && (
        <div className="section-body">
          {/* Laid out in the canonical groups the catalog assigns each field. */}
          <CanonicalSubGroup group="target_identity" heading="Target & identity">
            <div className="form-grid">
              <label className="full-width" data-catalog-path="config.jms.broker_url"><span>{runtimeConfigFieldDisplayLabel('config.jms.broker_url')}</span>
                <input value={script.config.jms?.broker_url || ''} placeholder="tcps://broker.example.com:55443"
                  onChange={e => patchJms({ broker_url: e.target.value })} /></label>
              <label data-catalog-path="config.jms.client_id"><span>{runtimeConfigFieldDisplayLabel('config.jms.client_id')}</span>
                <input value={script.config.jms?.client_id || ''} placeholder="apexload-{{fn.uuid()}}"
                  onChange={e => patchJms({ client_id: e.target.value })} /></label>
              {jmsProvider === 'solace' && (
                <label data-catalog-path="config.jms.message_vpn"><span>{runtimeConfigFieldDisplayLabel('config.jms.message_vpn')}</span>
                  <input value={script.config.jms?.message_vpn || ''} placeholder="default"
                    onChange={e => patchJms({ message_vpn: e.target.value })} />
                  <small className="form-hint">{JMS_MESSAGE_VPN_HELP}</small></label>
              )}
              <label data-catalog-path="config.jms.destination"><span>{runtimeConfigFieldDisplayLabel('config.jms.destination')}</span>
                <input value={script.config.jms?.destination || ''} placeholder="orders.in"
                  onChange={e => patchJms({ destination: e.target.value })} /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
            <div className="form-grid">
              <label data-catalog-path="config.jms.timeout_ms"><span>{runtimeConfigFieldDisplayLabel('config.jms.timeout_ms', { short: true })}</span>
                <MillisecondsInput valueMs={script.config.jms?.timeout_ms} fallbackMs={5000}
                  onChangeMs={value => patchJms({ timeout_ms: value ?? 0 })} /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="security_proxy_auth" heading="Security, proxy & auth">
            <div className="form-grid">
              <label data-catalog-path="config.jms.username"><span>{runtimeConfigFieldDisplayLabel('config.jms.username')}</span>
                <input value={script.config.jms?.username || ''}
                  onChange={e => patchJms({ username: e.target.value })} /></label>
              <CredentialField label="Password" path="config.jms.password" value={script.config.jms?.password}
                onChange={value => patchJms({ password: value })} />
            </div>
            <h5>Broker TLS</h5>
            <div className="form-grid">
              <label data-catalog-path="config.jms.tls.ca_cert_secret"><span>{runtimeConfigFieldDisplayLabel('config.jms.tls.ca_cert_secret')}</span>
                <input autoComplete="off" spellCheck={false} value={script.config.jms?.tls?.ca_cert_secret || ''} placeholder="jms-broker-ca"
                  onChange={e => patchJms({ tls: { ...script.config.jms?.tls, ca_cert_secret: e.target.value } })} /></label>
              <label data-catalog-path="config.jms.tls.trust_store_ref"><span>{runtimeConfigFieldDisplayLabel('config.jms.tls.trust_store_ref')}</span>
                <input value={script.config.jms?.tls?.trust_store_ref || ''} placeholder="truststore.jks"
                  onChange={e => patchJms({ tls: { ...script.config.jms?.tls, trust_store_ref: e.target.value } })} /></label>
              <label className="checkbox-label" data-catalog-path="config.jms.tls.insecure_skip_verify">
                <input type="checkbox" checked={script.config.jms?.tls?.insecure_skip_verify ?? false}
                  onChange={e => patchJms({ tls: { ...script.config.jms?.tls, insecure_skip_verify: e.target.checked } })} />
                <span>{runtimeConfigFieldDisplayLabel('config.jms.tls.insecure_skip_verify')}</span>
              </label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
            <div className="form-grid">
              <label className="checkbox-label" data-catalog-path="config.jms.mock">
                {/* The JMS adapter treats an unset mock as off (real broker). */}
                <input type="checkbox" checked={script.config.jms?.mock ?? false}
                  onChange={e => patchJms({ mock: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.jms.mock')}</span>
              </label>
              <SelectField label="Destination type" path="config.jms.destination_type" value={script.config.jms?.destination_type} defaultValue="queue"
                onChange={value => patchJms({ destination_type: value })} />
              <label data-catalog-path="config.jms.reply_to"><span>{runtimeConfigFieldDisplayLabel('config.jms.reply_to')}</span>
                <input value={script.config.jms?.reply_to || ''} placeholder="orders.reply"
                  onChange={e => patchJms({ reply_to: e.target.value })} /></label>
              {/* Every JMS provider consumes from a topic through a subscription
                  (Solace and IBM MQ topic consumers require one). */}
              <label data-catalog-path="config.jms.subscription"><span>{runtimeConfigFieldDisplayLabel('config.jms.subscription')}</span>
                <input value={script.config.jms?.subscription || ''} placeholder="orders-workers"
                  onChange={e => patchJms({ subscription: e.target.value })} /></label>
              <SelectField label="Acknowledgement" path="config.jms.acknowledgement" value={script.config.jms?.acknowledgement} defaultValue="auto"
                onChange={value => patchJms({ acknowledgement: value })} />
              <SelectField label="Delivery mode" path="config.jms.delivery_mode" value={script.config.jms?.delivery_mode} defaultValue="persistent"
                onChange={value => patchJms({ delivery_mode: value })} />
            </div>
            <KeyValueMapField
              label="Connection properties"
              path="config.jms.properties"
              value={script.config.jms?.properties}
              keyPlaceholder="Property name"
              valuePlaceholder="Value"
              addLabel="Add property"
              onChange={properties => patchJms({ properties })}
            />
          </CanonicalSubGroup>
          <CanonicalSubGroup group="target_identity" className="parameter-empty-state runtime-protocol-build-note">
            {jmsProvider === 'ibmmq'
              ? 'IBM MQ supports mock replay only; real-mode validation fails closed until a governed MQI adapter is present.'
              : `${formatScriptProtocolLabel(script.protocol)} real execution requires a build that includes its provider adapter; use mock replay for local shakeout.`}
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}

export interface WebRuntimeCompatibilitySectionProps extends RuntimeSettingsSectionProps {
  httpProxyMode: string
  httpProxySummary: string
  onOpenCanonicalProxy?: () => void
}

export function WebRuntimeCompatibilitySection({ script, sectionIsActive, onSelectSection, onUpdateField, httpProxySummary, onOpenCanonicalProxy }: WebRuntimeCompatibilitySectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const isSoapScript = script.protocol.trim().toLowerCase() === 'soap'
  // A browser script applies the download filters and network emulation; the
  // HTTP replay's proxy, socket attributes, content checks, source IPs,
  // streaming and data formatting do not reach the Playwright runtime.
  const browserScript = script.protocol.trim().toLowerCase() === 'browser'

  return (
    <div className={`settings-section ${runtimeSectionIsActive('web_runtime') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('web_runtime')} onClick={() => selectRuntimeSettingsSection('web_runtime')}>
        <RuntimeSectionIcon section="web_runtime" />
        <span className="section-label">Web HTTP/HTML compatibility</span>
        <span className="section-summary">
          {!browserScript && httpProxySummary !== 'Default'
            ? httpProxySummary
            : script.config.web_runtime?.content_checks?.length
            ? `${script.config.web_runtime.content_checks.length} content checks`
            : effectiveNetworkSimulationMode(script.config.web_runtime?.network_simulation) || 'Compatibility settings'}
        </span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('web_runtime') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('web_runtime') && (
        <div className="section-body">
          <div className="cell-muted" style={{ marginBottom: 12 }}>
            These settings are captured in the draft now so Web HTTP/HTML scripts can mirror source runtime coverage even where full APEX Load execution support is still rolling out.
          </div>
          {!browserScript && <>
          <div className="http-cache-canonical-note" role="note" data-testid="web-runtime-canonical-proxy-note" style={{ marginBottom: 12 }}>
            <span>
              Proxy routing (proxy mode, PAC URL, proxy URL and bypass hosts) is managed in Security, proxy &amp; auth → HTTP transport → Proxy ({httpProxySummary}).
            </span>
            {onOpenCanonicalProxy && (
              <button type="button" className="link-button runtime-override-action-link" onClick={onOpenCanonicalProxy}>
                Open proxy settings
              </button>
            )}
          </div>
          </>}
          {!browserScript && <>
          <div className="settings-sub-group">
            <h5>Additional attributes</h5>
            <label data-catalog-path="config.web_runtime.additional_attributes" className="full-width">
              <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.additional_attributes')}</span>
              <ParsedDraftTextarea rows={4} placeholder={'env=perf\nregion=east'} value={script.config.web_runtime?.additional_attributes}
                parse={parseKeyValueLines} format={formatKeyValueLines}
                onValue={attributes => updateField('config.web_runtime', {
                  ...script.config.web_runtime,
                  additional_attributes: attributes,
                })} />
            </label>
          </div>
          </>}
          <div className="settings-sub-group">
            <div className="sub-header">
              <h5>Download filters</h5>
              {isSoapScript && (
                <SoapInactiveBadge block="download_filters" />
              )}
            </div>
            <div className="form-grid">
              <label data-catalog-path="config.web_runtime.download_filters.mode">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.download_filters.mode')}</span>
                <select value={script.config.web_runtime?.download_filters?.mode || 'none'}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    download_filters: {
                      ...script.config.web_runtime?.download_filters,
                      mode: e.target.value,
                    },
                  })}>
                  <option value="none">No filters</option>
                  <option value="allow_list">Allow list</option>
                  <option value="block_list">Block list</option>
                </select>
              </label>
              <label data-catalog-path="config.web_runtime.download_filters.hosts" className="full-width">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.download_filters.hosts')}</span>
                <ParsedDraftTextarea rows={4} placeholder={'cdn.example.test\nmetrics.example.test'} value={script.config.web_runtime?.download_filters?.hosts}
                  parse={parseLineList} format={formatLineList}
                  onValue={hosts => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    download_filters: {
                      ...script.config.web_runtime?.download_filters,
                      hosts,
                    },
                  })} />
              </label>
            </div>
          </div>
          {!browserScript && <>
          <div className="settings-sub-group" data-testid="web-runtime-content-checks" data-catalog-path="config.web_runtime.content_checks">
            <h5>Content check</h5>
            <ContentCheckRows
              checks={script.config.web_runtime?.content_checks || []}
              onChange={contentChecks => updateField('config.web_runtime', {
                ...script.config.web_runtime,
                content_checks: contentChecks,
              })}
              onAdd={() => updateField('config.web_runtime', {
                ...script.config.web_runtime,
                content_checks: [...(script.config.web_runtime?.content_checks || []), { text: '', scope: 'any_response', fail_if_found: true }],
              })}
              rowClassName="form-grid runtime-repeat-card"
              addButtonClassName="btn btn-secondary"
            />
          </div>
          </>}
          <div className="settings-sub-group">
            <h5>Network emulation</h5>
            <div className="form-grid">
              <label data-catalog-path="config.web_runtime.network_simulation.mode">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.network_simulation.mode')}</span>
                <select value={effectiveNetworkSimulationMode(script.config.web_runtime?.network_simulation) || 'max'}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    network_simulation: {
                      ...script.config.web_runtime?.network_simulation,
                      mode: e.target.value,
                    },
                  })}>
                  <option value="max">Maximum throughput</option>
                  <option value="preset">Preset profile</option>
                  <option value="custom">Custom profile</option>
                </select>
              </label>
              <label data-catalog-path="config.web_runtime.network_simulation.preset">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.network_simulation.preset')}</span>
                <select value={script.config.web_runtime?.network_simulation?.preset || 'dsl'}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    network_simulation: {
                      ...script.config.web_runtime?.network_simulation,
                      preset: e.target.value,
                    },
                  })}>
                  {NETWORK_PRESET_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                </select>
              </label>
              <label data-catalog-path="config.web_runtime.network_simulation.bandwidth_kbps">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.network_simulation.bandwidth_kbps')}</span>
                <input type="number" value={script.config.web_runtime?.network_simulation?.bandwidth_kbps || 0}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    network_simulation: {
                      ...script.config.web_runtime?.network_simulation,
                      bandwidth_kbps: Number(e.target.value),
                    },
                  })} />
              </label>
              <label data-catalog-path="config.web_runtime.network_simulation.download_kbps">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.network_simulation.download_kbps')}</span>
                <input type="number" min="0" value={script.config.web_runtime?.network_simulation?.download_kbps || 0}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    network_simulation: {
                      ...script.config.web_runtime?.network_simulation,
                      download_kbps: Number(e.target.value),
                    },
                  })} />
              </label>
              <label data-catalog-path="config.web_runtime.network_simulation.upload_kbps">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.network_simulation.upload_kbps')}</span>
                <input type="number" min="0" value={script.config.web_runtime?.network_simulation?.upload_kbps || 0}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    network_simulation: {
                      ...script.config.web_runtime?.network_simulation,
                      upload_kbps: Number(e.target.value),
                    },
                  })} />
              </label>
              <label data-catalog-path="config.web_runtime.network_simulation.latency_ms">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.network_simulation.latency_ms')}</span>
                <MillisecondsInput valueMs={script.config.web_runtime?.network_simulation?.latency_ms}
                  onChangeMs={value => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    network_simulation: {
                      ...script.config.web_runtime?.network_simulation,
                      latency_ms: value ?? 0,
                    },
                  })} />
              </label>
              <label data-catalog-path="config.web_runtime.network_simulation.jitter_ms">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.network_simulation.jitter_ms')}</span>
                <MillisecondsInput valueMs={script.config.web_runtime?.network_simulation?.jitter_ms}
                  onChangeMs={value => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    network_simulation: {
                      ...script.config.web_runtime?.network_simulation,
                      jitter_ms: value ?? 0,
                    },
                  })} />
              </label>
              <label data-catalog-path="config.web_runtime.network_simulation.packet_loss_pct">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.network_simulation.packet_loss_pct')}</span>
                <input type="number" min="0" max="100" step="0.1" value={script.config.web_runtime?.network_simulation?.packet_loss_pct || 0}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    network_simulation: {
                      ...script.config.web_runtime?.network_simulation,
                      packet_loss_pct: Number(e.target.value),
                    },
                  })} />
              </label>
            </div>
          </div>
          {!browserScript && <>
          <div className="settings-sub-group" data-testid="web-runtime-source-ips" data-catalog-path="config.web_runtime.source_ips">
            <h5>Source IPs (IP spoofing)</h5>
            <div className="cell-muted" style={{ marginBottom: 12 }}>
              One IP per line. VUsers bind outgoing connections round-robin across this pool so the test presents many client addresses. The generator host must own these addresses.
            </div>
            <ParsedDraftTextarea
              className="settings-input"
              aria-label="Source IP pool"
              rows={3}
              value={script.config.web_runtime?.source_ips}
              parse={parseLineList}
              format={formatLineList}
              onValue={sourceIps => updateField('config.web_runtime', {
                ...script.config.web_runtime,
                source_ips: sourceIps,
              })}
              placeholder={'10.0.0.5\n10.0.0.6'}
            />
          </div>
          </>}
          <div className="settings-sub-group" data-testid="web-runtime-network-profiles" data-catalog-path="config.web_runtime.network_profiles">
            <h5>Network profile mix</h5>
            <div className="cell-muted" style={{ marginBottom: 12 }}>
              Distribute VUsers across weighted network conditions (e.g. 30% 3G / 70% 4G). A profile's mode and values replace the single profile above; a profile left on Inherit keeps it. Per-profile response metrics appear in results.
            </div>
            <NetworkProfileRows
              profiles={script.config.web_runtime?.network_profiles || []}
              inherited={script.config.web_runtime?.network_simulation}
              onChange={next => updateField('config.web_runtime', {
                ...script.config.web_runtime,
                network_profiles: next,
              })}
              rowClassName="form-grid runtime-repeat-card"
              addButtonClassName="btn btn-secondary"
              removeButtonClassName="btn btn-ghost"
            />
          </div>
          {!browserScript && <>
          <div className="settings-sub-group">
            <h5>Streaming</h5>
            <div className="cell-muted" style={{ marginBottom: 12 }}>
              Streaming settings apply runtime pacing to media-like HTTP responses.
            </div>
            <div className="form-grid">
              <label data-catalog-path="config.web_runtime.streaming.mode">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.streaming.mode')}</span>
                <select value={script.config.web_runtime?.streaming?.mode || 'adaptive'}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    streaming: {
                      ...script.config.web_runtime?.streaming,
                      mode: e.target.value,
                    },
                  })}>
                  <option value="adaptive">Adaptive bitrate</option>
                  <option value="fixed">Fixed bitrate</option>
                </select>
              </label>
              <label data-catalog-path="config.web_runtime.streaming.buffer_size_seconds">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.streaming.buffer_size_seconds')}</span>
                {/* A whole number of seconds (Go int), bounded by the catalog. */}
                <input type="number" step={1}
                  min={STREAMING_BUFFER_FIELD?.min ?? 0} max={STREAMING_BUFFER_FIELD?.max}
                  aria-label={runtimeConfigFieldDisplayLabel('config.web_runtime.streaming.buffer_size_seconds')}
                  value={script.config.web_runtime?.streaming?.buffer_size_seconds ?? ''}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    streaming: {
                      ...script.config.web_runtime?.streaming,
                      buffer_size_seconds: parseIntegerInput(e.target.value, STREAMING_BUFFER_FIELD?.min ?? 0, STREAMING_BUFFER_FIELD?.max),
                    },
                  })} />
              </label>
              <label data-catalog-path="config.web_runtime.streaming.fixed_bitrate_kbps">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.streaming.fixed_bitrate_kbps')}</span>
                <input type="number" value={script.config.web_runtime?.streaming?.fixed_bitrate_kbps || 0}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    streaming: {
                      ...script.config.web_runtime?.streaming,
                      fixed_bitrate_kbps: Number(e.target.value),
                    },
                  })} />
              </label>
              <label data-catalog-path="config.web_runtime.streaming.bandwidth_estimation">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.streaming.bandwidth_estimation')}</span>
                <select value={script.config.web_runtime?.streaming?.bandwidth_estimation || 'rolling'}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    streaming: {
                      ...script.config.web_runtime?.streaming,
                      bandwidth_estimation: e.target.value,
                    },
                  })}>
                  <option value="rolling">Rolling</option>
                  <option value="instant">Instant</option>
                </select>
              </label>
            </div>
          </div>
          </>}
          {!browserScript && <>
          <div className="settings-sub-group">
            <h5>Data formatting</h5>
            <div className="form-grid">
              <label data-catalog-path="config.web_runtime.data_formatting.auto_detect" className="checkbox-label">
                <input type="checkbox" checked={script.config.web_runtime?.data_formatting?.auto_detect || false}
                  onChange={e => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    data_formatting: {
                      ...script.config.web_runtime?.data_formatting,
                      auto_detect: e.target.checked,
                    },
                  })} />
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.data_formatting.auto_detect')}</span>
              </label>
              <label data-catalog-path="config.web_runtime.data_formatting.chain" className="full-width">
                <span>{runtimeConfigFieldDisplayLabel('config.web_runtime.data_formatting.chain')}</span>
                <ParsedDraftTextarea rows={4} placeholder={'base64\ngzip mode=decode\njson_to_xml'} value={script.config.web_runtime?.data_formatting?.chain}
                  parse={parseDFEChain} format={formatDFEChain}
                  onValue={chain => updateField('config.web_runtime', {
                    ...script.config.web_runtime,
                    data_formatting: {
                      ...script.config.web_runtime?.data_formatting,
                      chain,
                    },
                  })} />
              </label>
            </div>
          </div>
          </>}
        </div>
      )}
    </div>
  )
}

export interface ImportedSourceRuntimeSectionProps {
  sectionIsActive: (section: RuntimeSettingsSectionId) => boolean
  onSelectSection: (section: RuntimeSettingsSectionId) => void
  importedRuntimeFileNames: string[]
  importedRuntimeFiles: Record<string, ImportedRuntimeFileSections>
  importedRuntimeDispositions: ImportedRuntimeDispositions
  importedDispositionSummary: { mapped: number; compatibility: number; nonApplicable: number; unclassified: number; total: number }
  runLogic?: ScriptDefinition['config']['run_logic']
  onNavigateConfigField?: (fieldPath: string) => void
  onOpenSourceMapping?: () => void
}

const LONG_INI_VALUE_CHARS = 120

function isSensitiveIniKey(key: string): boolean {
  return isSensitiveCredentialPreviewName(key) || isPasswordLikeFieldName(key)
}

// RunLogicBlockItem renders one imported run-logic block and its children.
function RunLogicBlockItem({ block }: { block: RunLogicBlock }) {
  const mode = block.mode || 'sequential'
  const percentage = mode === 'percentage'
  // Weights are relative, so each child's share is its weight over the total.
  const totalWeight = block.children.reduce((sum, child) => sum + Math.max(child.weight || 0, 0), 0)
  return (
    <li>
      <strong>{block.name || 'Block'}</strong> <span>({mode}{block.iterations && block.iterations > 1 ? `, ${block.iterations} iterations` : ''})</span>
      <ul>
        {block.children.map((child, index) => child.block
          ? <RunLogicBlockItem key={index} block={child.block} />
          : <li key={index}>{child.action}{percentage && totalWeight > 0 ? ` — ${Math.round(Math.max(child.weight || 0, 0) * 1000 / totalWeight) / 10}%` : ''}</li>)}
      </ul>
    </li>
  )
}

export function ImportedSourceRuntimeSection({
  sectionIsActive,
  onSelectSection,
  importedRuntimeFileNames,
  importedRuntimeFiles,
  importedRuntimeDispositions,
  importedDispositionSummary,
  runLogic,
  onNavigateConfigField,
  onOpenSourceMapping,
}: ImportedSourceRuntimeSectionProps) {
  const companionRail = useRuntimeCompanionRail()
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const groupCounts = new Map<string, number>()
  let totalIniKeys = 0
  for (const sections of Object.values(importedRuntimeFiles)) {
    for (const [sectionName, keys] of Object.entries(sections)) {
      const count = Object.keys(keys).length
      if (count > 0) {
        groupCounts.set(sectionName, (groupCounts.get(sectionName) || 0) + count)
        totalIniKeys += count
      }
    }
  }
  const groupNames = [...groupCounts.keys()].sort((left, right) => left.trim().localeCompare(right.trim()))
  const [hiddenGroups, setHiddenGroups] = useState<Set<string>>(() => (
    totalIniKeys > 25 ? new Set(groupNames) : new Set()
  ))
  const [revealedKeys, setRevealedKeys] = useState<Record<string, boolean>>({})
  const [expandedLongKeys, setExpandedLongKeys] = useState<Record<string, boolean>>({})
  const selectedGroupCount = groupNames.filter(name => !hiddenGroups.has(name)).length
  const toggleGroup = (name: string) => setHiddenGroups(previous => {
    const next = new Set(previous)
    if (next.has(name)) next.delete(name)
    else next.add(name)
    return next
  })

  const mappedConfigFields = Array.from(new Set(
    Object.values(importedRuntimeDispositions).flatMap(sections =>
      Object.values(sections).flatMap(keys =>
        Object.values(keys).flatMap(item => (item.fields || []).filter(field => field.startsWith('config.'))),
      ),
    ),
  )).sort()

  return (
    <div className={`settings-section ${runtimeSectionIsActive('imported_source') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('imported_source')} onClick={() => selectRuntimeSettingsSection('imported_source')}>
        <RuntimeSectionIcon section="imported_source" />
        <span className="section-label">Imported source runtime settings</span>
        <span className="section-summary">
          {importedDispositionSummary.total > 0
            ? `${importedDispositionSummary.mapped} mapped · ${importedDispositionSummary.compatibility} compatibility-only · ${importedDispositionSummary.nonApplicable} not applicable${importedDispositionSummary.unclassified > 0 ? ` · ${importedDispositionSummary.unclassified} unclassified` : ''}`
            : 'Preserved source files'}
        </span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('imported_source') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('imported_source') && (
        <div className="section-body">
          {runLogic?.blocks?.length ? (
            <section className="imported-runtime-run-order" aria-label="Imported run logic">
              <h4>Imported run logic</h4>
              {!companionRail && <p><strong>Drives execution.</strong> Each iteration runs these blocks in order: a sequential block runs its children in order, a random block runs one child, and a percentage block runs one child by weight. Each child names an imported action group.</p>}
              <ul className="imported-run-logic-blocks">{runLogic.blocks.map((block, index) => <RunLogicBlockItem key={index} block={block} />)}</ul>
            </section>
          ) : (
            <section className="imported-runtime-run-order" aria-label="Preserved run order">
              <h4>Preserved run order</h4>
              <p><strong>Preserved only — does not affect execution.</strong>{!companionRail && ' The engine runs init, the authored action list, and teardown in that order. These imported values are migration evidence.'}</p>
              <dl><dt>Block scheduling</dt><dd>{runLogic?.block_scheduling || 'Not specified'}</dd><dt>Action sequence</dt><dd>{runLogic?.action_sequence?.join(', ') || 'Not specified'}</dd></dl>
              {!companionRail && <p>Implement branching or repetition in executable control-flow actions. Change action order in the Action editor.</p>}
            </section>
          )}
          {onOpenSourceMapping ? (
            <section className="imported-runtime-summary-card" aria-label="Imported runtime archive summary">
              <div className="imported-runtime-summary-head">
                <div>
                  <h4>Preserved INI &amp; profile archive</h4>
                  <p>
                    {importedRuntimeFileNames.length} imported file{importedRuntimeFileNames.length === 1 ? '' : 's'} ({totalIniKeys} raw keys across {groupNames.length} section{groupNames.length === 1 ? '' : 's'}).
                  </p>
                </div>
                <button
                  type="button"
                  className="btn btn-sm btn-secondary"
                  data-testid="open-runtime-archive-button"
                  onClick={onOpenSourceMapping}
                >
                  Inspect full INI archive in Source Mapping →
                </button>
              </div>
              {mappedConfigFields.length > 0 && onNavigateConfigField && (
                <div className="imported-runtime-mapped-chips" aria-label="Mapped runtime settings">
                  <span>Mapped fields:</span>
                  {mappedConfigFields.slice(0, 12).map(fieldPath => (
                    <button
                      key={fieldPath}
                      type="button"
                      className="ux-type-chip ux-type-chip--accent"
                      onClick={() => onNavigateConfigField(fieldPath)}
                    >
                      {fieldPath.replace(/^config\./, '')}
                    </button>
                  ))}
                  {mappedConfigFields.length > 12 && (
                    <span className="ux-type-chip">+{mappedConfigFields.length - 12} more</span>
                  )}
                </div>
              )}
            </section>
          ) : (
            <>
              {groupNames.length > 0 && <p className="new-test-inline-note">
                Every runtime setting found in the imported LoadRunner archive, exactly as the source declared it, with the
                disposition APEX Load applied. Mapped settings are editable in the sections on the left; compatibility-only and
                not-applicable rows are preserved read-only so nothing from the source is silently dropped.
              </p>}
              {groupNames.length > 0 && <div className="imported-runtime-groups" role="group" aria-label="Imported runtime setting groups">
                <div className="imported-runtime-groups-heading"><strong>Show groups</strong><span>{selectedGroupCount} of {groupNames.length} selected</span></div>
                <div className="imported-runtime-group-actions"><button type="button" className="btn btn-sm btn-ghost" onClick={() => setHiddenGroups(new Set())} disabled={selectedGroupCount === groupNames.length}>All</button><button type="button" className="btn btn-sm btn-ghost" onClick={() => setHiddenGroups(new Set(groupNames))} disabled={selectedGroupCount === 0}>None</button></div>
                <div className="imported-runtime-group-pills">{groupNames.map(name => <button type="button" key={name} className={`imported-runtime-group-pill ${hiddenGroups.has(name) ? '' : 'selected'}`} aria-pressed={!hiddenGroups.has(name)} onClick={() => toggleGroup(name)}>[{name.trim() || 'General'}] <span>{groupCounts.get(name)}</span></button>)}</div>
              </div>}
              {groupNames.length > 0 && selectedGroupCount === 0 && <p className="imported-runtime-empty-groups" role="status">No groups selected. Choose a group or select All to show its settings.</p>}
              <div className="parameter-sidebar-list">
                {importedRuntimeFileNames.map(fileName => {
                  const sections = importedRuntimeFiles[fileName] || {}
                  const fileDispositions = importedRuntimeDispositions[fileName]
                  const selectedProfile = Boolean(fileDispositions)
                  const sectionNames = Object.keys(sections).filter(name => !hiddenGroups.has(name) && Object.keys(sections[name] || {}).length > 0).sort((left, right) => left.trim().localeCompare(right.trim()))
                  if (sectionNames.length === 0) return null
                  return (
                    <section key={`imported-runtime-file-${fileName}`} className="imported-runtime-file">
                      <div className="imported-runtime-file-header">
                        <strong>{fileName}</strong>
                        <span className="repository-status-pill imported-runtime-file-tag">
                          {selectedProfile ? 'Selected runtime profile' : 'Not selected at import — preserved only'}
                        </span>
                      </div>
                      {sectionNames.map(sectionName => {
                        const keys = sections[sectionName] || {}
                        const keyNames = Object.keys(keys).sort((left, right) => left.localeCompare(right))
                        if (keyNames.length === 0) return null
                        const trimmedSectionName = sectionName.trim() || 'General'
                        return (
                          <div key={`imported-runtime-${fileName}-${sectionName}`} className="section-body imported-runtime-section">
                            <h5 className="panel-title cell-mono imported-runtime-section-title">[{trimmedSectionName}]</h5>
                            <div className="script-parameter-table-wrap imported-runtime-table-wrap">
                              <table className="script-parameter-table imported-runtime-table" data-table-pagination="off">
                                <colgroup>
                                  <col className="imported-runtime-col-key" />
                                  <col className="imported-runtime-col-value" />
                                  <col className="imported-runtime-col-disposition" />
                                </colgroup>
                                <thead>
                                  <tr>
                                    <th scope="col">Setting</th>
                                    <th scope="col">Source value</th>
                                    <th scope="col">Disposition</th>
                                  </tr>
                                </thead>
                                <tbody>
                                  {keyNames.map(key => {
                                    const disposition: ImportedRuntimeSettingDisposition | undefined = fileDispositions?.[sectionName]?.[key]
                                    const dispositionTone = disposition?.status === 'mapped'
                                      ? 'healthy'
                                      : disposition?.status === 'compatibility_only'
                                        ? 'warning'
                                        : disposition?.status === 'unclassified' || !disposition
                                          ? 'danger'
                                          : ''
                                    const tooltip = [
                                      disposition?.note,
                                      disposition?.fields?.length ? `Destination: ${disposition.fields.join(', ')}` : '',
                                      disposition?.parity_id ? `Parity entry: ${disposition.parity_id}` : '',
                                    ].filter(Boolean).join('\n')
                                    const rowId = `${fileName}:${sectionName}:${key}`
                                    const rawValue = keys[key] ?? ''
                                    const sensitive = isSensitiveIniKey(key) && rawValue !== ''
                                    const isRevealed = Boolean(revealedKeys[rowId])
                                    const isLong = rawValue.length > LONG_INI_VALUE_CHARS
                                    const isExpanded = Boolean(expandedLongKeys[rowId])
                                    const shownValue = sensitive && !isRevealed
                                      ? '••••••'
                                      : (isLong && !isExpanded ? `${rawValue.slice(0, LONG_INI_VALUE_CHARS)}…` : rawValue)
                                    const clickableFields = onNavigateConfigField
                                      ? (disposition?.fields || []).filter(field => field.startsWith('config.'))
                                      : []
                                    return (
                                      <tr key={`imported-runtime-${fileName}-${sectionName}-${key}`}>
                                        <td className="cell-mono imported-runtime-key">{key}</td>
                                        <td className="cell-mono imported-runtime-value">
                                          {rawValue === '' ? <em>(empty)</em> : (
                                            <div className="imported-runtime-value-cell">
                                              <span>{shownValue}</span>
                                              {sensitive && (
                                                <button
                                                  type="button"
                                                  className="btn btn-sm btn-ghost"
                                                  aria-pressed={isRevealed}
                                                  aria-label={`${isRevealed ? 'Hide' : 'Reveal'} value for ${key}`}
                                                  onClick={() => setRevealedKeys(prev => ({ ...prev, [rowId]: !prev[rowId] }))}
                                                >
                                                  {isRevealed ? 'Hide' : 'Reveal'}
                                                </button>
                                              )}
                                              {(!sensitive || isRevealed) && isLong && (
                                                <button
                                                  type="button"
                                                  className="btn btn-sm btn-ghost"
                                                  aria-expanded={isExpanded}
                                                  onClick={() => setExpandedLongKeys(prev => ({ ...prev, [rowId]: !prev[rowId] }))}
                                                >
                                                  {isExpanded ? 'Collapse' : 'Expand'}
                                                </button>
                                              )}
                                            </div>
                                          )}
                                        </td>
                                        <td>
                                          <div className="imported-runtime-disposition-cell">
                                            <span className={`repository-status-pill imported-runtime-disposition ${dispositionTone}`} title={tooltip || undefined}>
                                              {selectedProfile ? formatRuntimeDispositionLabel(disposition) : 'Preserved (profile not selected)'}
                                            </span>
                                            {clickableFields.map(fieldPath => (
                                              <button
                                                key={fieldPath}
                                                type="button"
                                                className="ux-type-chip ux-type-chip--accent"
                                                onClick={() => onNavigateConfigField?.(fieldPath)}
                                              >
                                                Open {fieldPath.replace(/^config\./, '')} →
                                              </button>
                                            ))}
                                          </div>
                                        </td>
                                      </tr>
                                    )
                                  })}
                                </tbody>
                              </table>
                            </div>
                          </div>
                        )
                      })}
                    </section>
                  )
                })}
              </div>
            </>
          )}
        </div>
      )}
    </div>
  )
}
