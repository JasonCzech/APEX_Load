import { useId, useState } from 'react'
import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import AuthHostsField from './AuthHostsField'
import { BrowserAccessFields } from './BrowserAccessFields'
import { CanonicalSubGroup } from './runtime-settings/CanonicalSubGroup'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'
import FieldHelpTip from './ux/FieldHelpTip'
import { HTTP3ExecutionNote } from './HTTP3ExecutionNote'
import { HTTPQUICSettingsFields } from './HTTPQUICSettingsFields'
import { HTTPReplayPolicyFields } from './HTTPReplayPolicyFields'
import { ParsedDraftTextarea } from './ParsedDraftText'
import HttpRequestDefaultsEditor, {
  SocketCompatibilityPanel,
  type HTTPRuntimeActionType,
} from './HttpRequestDefaultsEditor'
import { http3PolicyIssues, patchQUICConfig, quicPanelDisabledReason } from './httpQUICModel'
import {
  countHTTPDefaultHeaderErrors,
  countHTTPDefaultHeaders,
  countPinnedCookieErrors,
  countPinnedCookies,
  formatHTTPSettingsSummary,
} from './httpRequestDefaultsModel'
import { HTTP_VERSION_OPTIONS, inheritedHTTPActionVersion, isHTTP3Policy, scriptHTTPVersionSettings } from './httpVersionModel'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import { BrowserDiagnosticsFields, BrowserGeolocationFields, BrowserSessionSummary } from './ScriptBrowserRuntimeExtras'
import { getTlsMaxVersionHttp3Warning } from './runtime-settings'
import { useHttpProxyModeDefault } from './debugEngineDefaults'
import { AUTH_TYPE_OPTIONS, BROWSER_DOWNLOAD_RESOURCES_OPTIONS, BROWSER_QUIC_OPTIONS, MAX_HTTP_CONNS_PER_HOST, MAX_HTTP_REDIRECTS, PROXY_MODE_OPTIONS, normalizedProxyMode, unknownProxyMode, unsetProxyModeLabel } from './runtime-settings/scenarioOverrideOptions'
import { IntegerField, TriStateField } from './RuntimeConfigFieldControls'
import { catalogDefaultPlaceholder } from './protocolRuntimeOptions'
import MillisecondsInput from './MillisecondsInput'
import {
  BROWSER_DEVICE_PROFILES,
  formatBrowserDeviceProfileLabel,
  lookupBrowserDeviceProfile,
} from './scriptEditorWorkbench'
import {
  HTTP_TRANSPORT_PANEL_HEADINGS,
  HTTP_TRANSPORT_TAB_OPTIONS,
  buildScriptRuntimeSummary,
  formatLineList,
  getRuntimeProtocolCapabilities,
  httpTransportTabIsAvailable,
  parseLineList,
  type HTTPTransportTabId,
} from './scriptEditorRuntimeSettingsModel'
import { scriptHTTPSettingsWriters } from './scriptHttpSettingsWriters'
import { scriptInactiveProxyCredentialNotes } from './scriptSecretReferenceModel'
import { type RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'
import SoapInactiveBadge from './runtime-settings/SoapInactiveBadge'

const WEBKIT_INSTALL_ADVISORY = 'WebKit execution requires Playwright WebKit assets installed on the controller host. Run go run github.com/playwright-community/playwright-go/cmd/playwright@v0.5700.1 install webkit before running browser tests or replay sessions.'

export interface HttpTransportRuntimeSectionProps extends RuntimeSettingsSectionProps {
  /**
   * The HTTP transport panels to show, each as a sub-section with its own
   * heading (a canonical group shows its own: Transport shows connection and
   * timeouts, Security shows TLS, proxy and authentication).
   */
  httpTransportTabs: readonly HTTPTransportTabId[]
  /** When set, hides all HTTP transport sub-panels except the active vertical tab while keeping them mounted. */
  activeHttpTransportTab?: HTTPTransportTabId
  /** Suppress the standalone persistent HTTP summary footer when an ancestor view renders a unified summary. */
  hidePersistentSummary?: boolean
  onAddHTTPRuntimeAction?: (type: HTTPRuntimeActionType) => void
}

/**
 * The Author view's HTTP Transport section and its sub-tabs: request
 * defaults, session and cache, connection, timeouts, TLS, proxy,
 * authentication and (for browser scripts) the Playwright browser.
 */
export function HttpTransportRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField, httpTransportTabs, activeHttpTransportTab, hidePersistentSummary = false, onAddHTTPRuntimeAction }: HttpTransportRuntimeSectionProps) {
  const clientCertInputId = useId()
  const proxyPasswordId = useId()
  const authPasswordId = useId()
  const companionRail = useRuntimeCompanionRail()
  const [showProxyPassword, setShowProxyPassword] = useState(false)
  const [showAuthPassword, setShowAuthPassword] = useState(false)
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const subHeadingClassName = activeHttpTransportTab !== undefined
    ? 'runtime-group-subsection-heading sr-only'
    : 'runtime-group-subsection-heading'
  const badgedSubHeadingLabelClass = activeHttpTransportTab !== undefined ? 'sr-only' : undefined
  const showTab = (tab: HTTPTransportTabId) => httpTransportTabs.includes(tab) && httpTransportTabIsAvailable(tab, script.protocol)
  const panelHidden = (tab: HTTPTransportTabId) => (activeHttpTransportTab !== undefined && activeHttpTransportTab !== tab ? true : undefined)
  const isSoapScript = getRuntimeProtocolCapabilities(script.protocol).soap
  const httpVersionSettings = scriptHTTPVersionSettings(script.protocol, script.config.http?.version)
  // The policy the engine applies: an explicit config.http.version, else the
  // protocol alias default (protocol "http/3" inherits exact HTTP/3).
  const inheritedHTTPPolicy = inheritedHTTPActionVersion(script.protocol, script.config.http?.version)
  const effectiveHTTPPolicy = inheritedHTTPPolicy === null || inheritedHTTPPolicy === 'auto' ? undefined : inheritedHTTPPolicy
  // effectiveHTTPPolicy already resolves the protocol alias; resolving it
  // again would turn an explicit "auto" on an "http/3" script back into HTTP/3.
  const tlsMaxVersionHttp3Warning = getTlsMaxVersionHttp3Warning(
    effectiveHTTPPolicy,
    script.config.http?.tls?.max_version,
  )
  const selectedBrowserEngine = script.config.browser?.engine || 'chromium'
  const selectedBrowserProfile = lookupBrowserDeviceProfile(script.config.browser?.device_profile)
  const browserEngineAdvisory = selectedBrowserProfile && selectedBrowserProfile.engine !== selectedBrowserEngine
    ? `${selectedBrowserProfile.name} requires ${selectedBrowserProfile.engine}. Choose a matching engine or switch to a compatible preset.`
    : selectedBrowserEngine === 'webkit'
      ? WEBKIT_INSTALL_ADVISORY
      : ''
  const { httpProxyMode } = buildScriptRuntimeSummary(script)
  const proxyModeFleetDefault = useHttpProxyModeDefault()
  const storedUnknownProxyMode = unknownProxyMode(script.config.http?.proxy_mode)
  // Unset is saved as an absent key, so the script keeps following the default.
  const selectProxyMode = (mode: string) => {
    const http = { ...script.config.http }
    if (mode) http.proxy_mode = mode
    else delete http.proxy_mode
    updateField('config.http', http)
  }
  // The 'browser' sub-tab edits config.browser.* (Playwright runtime) and is
  // shown only for browser-protocol scripts; HTTP scripts use the top-level
  // Browser Emulation section.
  const visibleHTTPTransportTabs = HTTP_TRANSPORT_TAB_OPTIONS.filter(tab => httpTransportTabIsAvailable(tab.id, script.protocol))
  const browserTransportTabVisible = visibleHTTPTransportTabs.some(tab => tab.id === 'browser')
  const { httpSettingsValue, updateBrowserEmulationCache, updateHTTPSettings } = scriptHTTPSettingsWriters(script, updateField)
  const defaultHeaderCount = countHTTPDefaultHeaders(httpSettingsValue)
  const pinnedCookieCount = countPinnedCookies(httpSettingsValue)
  const requestDefaultErrorCount = countHTTPDefaultHeaderErrors(httpSettingsValue)
  const pinnedCookieErrorCount = countPinnedCookieErrors(httpSettingsValue)
  return (
    <div className={`settings-section ${runtimeSectionIsActive('http') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('http')} onClick={() => selectRuntimeSettingsSection('http')}>
        <RuntimeSectionIcon section="http" />
        <span className="section-label">HTTP transport</span>
        <span className="section-summary">
          {formatHTTPSettingsSummary(
            httpSettingsValue,
            Boolean(script.config.browser_emulation?.cache?.new_user_each_iteration),
          )}
        </span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('http') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('http') && (
        <div className="section-body">
            <>
          {showTab('request_defaults') && <div
            id="http-transport-panel-request-defaults"
            className="settings-sub-group http-transport-tab-panel"
            role="group"
            aria-labelledby="http-transport-heading-request_defaults"
            hidden={panelHidden('request_defaults')}
          >
            <h4 id="http-transport-heading-request_defaults" className="runtime-group-subsection-heading">
              <span className={badgedSubHeadingLabelClass}>{HTTP_TRANSPORT_PANEL_HEADINGS.request_defaults}</span>
              <span className="http-tab-count">
                {badgedSubHeadingLabelClass ? `${defaultHeaderCount} default ${defaultHeaderCount === 1 ? 'header' : 'headers'}` : defaultHeaderCount}
              </span>
              {requestDefaultErrorCount > 0 && (
                <span
                  className="http-tab-error"
                  aria-label={`${requestDefaultErrorCount} request default ${requestDefaultErrorCount === 1 ? 'error' : 'errors'}`}
                >
                  {requestDefaultErrorCount} {requestDefaultErrorCount === 1 ? 'error' : 'errors'}
                </span>
              )}
            </h4>
            <HttpRequestDefaultsEditor
              actions={[...(script.init || []), ...(script.actions || []), ...(script.teardown || [])]}
              newUserEachIteration={Boolean(script.config.browser_emulation?.cache?.new_user_each_iteration)}
              onAddRuntimeAction={onAddHTTPRuntimeAction}
              onChange={updateHTTPSettings}
              onNewUserEachIterationChange={enabled => updateBrowserEmulationCache({ new_user_each_iteration: enabled })}
              originLabel="Script value"
              section="request"
              value={httpSettingsValue}
            />
          </div>}
          {showTab('session_cache') && <div
            id="http-transport-panel-session-cache"
            className="settings-sub-group http-transport-tab-panel"
            role="group"
            aria-labelledby="http-transport-heading-session_cache"
            hidden={panelHidden('session_cache')}
          >
            <h4 id="http-transport-heading-session_cache" className="runtime-group-subsection-heading">
              <span className={badgedSubHeadingLabelClass}>{HTTP_TRANSPORT_PANEL_HEADINGS.session_cache}</span>
              <span className="http-tab-count">
                {badgedSubHeadingLabelClass ? `${pinnedCookieCount} pinned ${pinnedCookieCount === 1 ? 'cookie' : 'cookies'}` : pinnedCookieCount}
              </span>
              {pinnedCookieErrorCount > 0 && (
                <span
                  className="http-tab-error"
                  aria-label={`${pinnedCookieErrorCount} pinned cookie ${pinnedCookieErrorCount === 1 ? 'error' : 'errors'}`}
                >
                  {pinnedCookieErrorCount} {pinnedCookieErrorCount === 1 ? 'error' : 'errors'}
                </span>
              )}
            </h4>
            {isSoapScript && (
              <div className="sub-header" style={{ marginBottom: 8 }}>
                <SoapInactiveBadge block="http_cache" />
              </div>
            )}
            <HttpRequestDefaultsEditor
              actions={[...(script.init || []), ...(script.actions || []), ...(script.teardown || [])]}
              newUserEachIteration={Boolean(script.config.browser_emulation?.cache?.new_user_each_iteration)}
              onAddRuntimeAction={onAddHTTPRuntimeAction}
              onChange={updateHTTPSettings}
              onNewUserEachIterationChange={enabled => updateBrowserEmulationCache({ new_user_each_iteration: enabled })}
              section="session"
              value={httpSettingsValue}
            />
            <div className="form-grid"><HTTPReplayPolicyFields section="session" value={script.config.http} onChange={patch => updateField('config.http', { ...script.config.http, ...patch })} /></div>
          </div>}
          {showTab('timeouts') && <div
            id="http-transport-panel-timeouts"
            className="settings-sub-group http-transport-tab-panel"
            role="group"
            aria-labelledby="http-transport-heading-timeouts"
            hidden={panelHidden('timeouts')}
          >
            <h4 id="http-transport-heading-timeouts" className={subHeadingClassName}>{HTTP_TRANSPORT_PANEL_HEADINGS.timeouts}</h4>
            <div className="form-grid">
              <HTTPReplayPolicyFields section="timeouts" value={script.config.http} onChange={patch => updateField('config.http', { ...script.config.http, ...patch })} />
              <label data-catalog-path="config.http.connect_timeout_ms"><span>{runtimeConfigFieldDisplayLabel('config.http.connect_timeout_ms')}</span>
                <MillisecondsInput valueMs={script.config.http?.connect_timeout_ms} fallbackMs={30000}
                  onChangeMs={value => updateField('config.http', { ...script.config.http, connect_timeout_ms: value ?? 0 })} /></label>
              <label data-catalog-path="config.http.request_timeout_ms"><span>{runtimeConfigFieldDisplayLabel('config.http.request_timeout_ms')}</span>
                <MillisecondsInput valueMs={script.config.http?.request_timeout_ms} fallbackMs={60000}
                  onChangeMs={value => updateField('config.http', { ...script.config.http, request_timeout_ms: value ?? 0 })} /></label>
              <label data-catalog-path="config.http.tls_timeout_ms"><span>{runtimeConfigFieldDisplayLabel('config.http.tls_timeout_ms')}</span>
                <MillisecondsInput valueMs={script.config.http?.tls_timeout_ms} fallbackMs={10000}
                  onChangeMs={value => updateField('config.http', { ...script.config.http, tls_timeout_ms: value ?? 0 })} /></label>
              <label data-catalog-path="config.http.idle_timeout_ms"><span>{runtimeConfigFieldDisplayLabel('config.http.idle_timeout_ms')}</span>
                <MillisecondsInput valueMs={script.config.http?.idle_timeout_ms} fallbackMs={90000}
                  onChangeMs={value => updateField('config.http', { ...script.config.http, idle_timeout_ms: value ?? 0 })} /></label>
            </div>
          </div>}
          {showTab('connection') && <div
            id="http-transport-panel-connection"
            className="settings-sub-group http-transport-tab-panel"
            role="group"
            aria-labelledby="http-transport-heading-connection"
            hidden={panelHidden('connection')}
          >
            <h4 id="http-transport-heading-connection" className={subHeadingClassName}>{HTTP_TRANSPORT_PANEL_HEADINGS.connection}</h4>
            <div className="form-grid">
              <HTTPReplayPolicyFields section="connection" value={script.config.http} onChange={patch => updateField('config.http', { ...script.config.http, ...patch })} />
              <div className="runtime-field-with-tip" data-catalog-path="config.http.version">
                <div className="field-label-with-help">
                  <span className="runtime-field-caption">HTTP version</span>
                  <FieldHelpTip label="About HTTP version policy" title="HTTP version policy">
                    Effective script policy: {httpVersionSettings.effectiveLabel}. Explicit versions are exact; required HTTP/2 never falls back to HTTP/1.1. Each request can inherit this policy or select its own policy, including Auto.
                  </FieldHelpTip>
                </div>
                <select aria-label="HTTP version" value={httpVersionSettings.selection} aria-invalid={!httpVersionSettings.valid}
                  onChange={e => {
                    const value = e.target.value
                    if (HTTP_VERSION_OPTIONS.some(option => option.value === value)) updateField('config.http', { ...script.config.http, version: value })
                  }}>
                  {HTTP_VERSION_OPTIONS.map(option => (
                    <option key={option.value || 'default'} value={option.value}>{option.value === '' ? httpVersionSettings.defaultLabel : option.label}</option>
                  ))}
                  {!httpVersionSettings.valid && <option value="invalid" disabled>Unsupported script HTTP version</option>}
                  {httpVersionSettings.selection === 'existing-auto' && <option value="existing-auto" disabled>Existing automatic setting (preserved)</option>}
                </select>
              </div>
              {!httpVersionSettings.valid && <p role="alert">This script HTTP version is unsupported. Its original value is preserved until you choose a supported setting or edit the source JSON.</p>}
              {http3PolicyIssues(effectiveHTTPPolicy, { http: script.config.http, web: script.config.web_runtime, target: script.config.base_url }).map(issue => <p key={issue} className="full-width http3-policy-issue" role="alert">{issue}</p>)}
              {!companionRail ? (
                <div className="form-hint full-width">
                  Effective script policy: {httpVersionSettings.effectiveLabel}. Explicit versions are exact; required HTTP/2 never falls back to HTTP/1.1. Each request can inherit this policy or select its own policy, including Auto.
                  <HTTP3ExecutionNote policy={effectiveHTTPPolicy} />
                </div>
              ) : isHTTP3Policy(effectiveHTTPPolicy) ? (
                <div className="form-hint full-width">
                  <HTTP3ExecutionNote policy={effectiveHTTPPolicy} />
                </div>
              ) : null}
              <HTTPQUICSettingsFields value={script.config.http?.quic}
                disabledReason={quicPanelDisabledReason(script.config.http, script.config.web_runtime)}
                onChange={patch => updateField('config.http', { ...script.config.http, quic: patchQUICConfig(script.config.http?.quic, patch) })} />
              {/* Unset fields stay empty with the engine default as placeholder,
                  so a cleared value is unset rather than snapping back. */}
              <IntegerField label="Maximum connections per host" path="config.http.max_conns_per_host" min={0} max={MAX_HTTP_CONNS_PER_HOST}
                value={script.config.http?.max_conns_per_host} placeholder={catalogDefaultPlaceholder('config.http.max_conns_per_host')}
                onChange={value => updateField('config.http', { ...script.config.http, max_conns_per_host: value || undefined })} />
              <IntegerField label="Maximum idle connections" path="config.http.max_idle_conns" min={0} max={32}
                value={script.config.http?.max_idle_conns} placeholder={catalogDefaultPlaceholder('config.http.max_idle_conns')}
                onChange={value => updateField('config.http', { ...script.config.http, max_idle_conns: value || undefined })} />
              <IntegerField label="Maximum redirects" path="config.http.max_redirects" min={-1} max={MAX_HTTP_REDIRECTS}
                value={script.config.http?.max_redirects} placeholder={`${catalogDefaultPlaceholder('config.http.max_redirects')} (-1 disables redirects)`}
                onChange={value => updateField('config.http', { ...script.config.http, max_redirects: value })} />
              <TriStateField path="config.http.keep_alive" value={script.config.http?.keep_alive}
                onChange={value => updateField('config.http', { ...script.config.http, keep_alive: value })} />
              <details className="http-advanced-options full-width">
                <summary>Advanced connection guidance</summary>
                <p>Connection-specific headers require exact HTTP/1.1. Imported unsupported socket options remain in compatibility metadata for review rather than being sent to the operating system.</p>
              </details>
              <SocketCompatibilityPanel
                additionalAttributes={script.config.web_runtime?.additional_attributes}
                originLabel="Imported script"
              />
            </div>
          </div>}
          {showTab('tls') && <div
            id="http-transport-panel-tls"
            className="settings-sub-group http-transport-tab-panel"
            role="group"
            aria-labelledby="http-transport-heading-tls"
            hidden={panelHidden('tls')}
          >
            <h4 id="http-transport-heading-tls" className={subHeadingClassName}>{HTTP_TRANSPORT_PANEL_HEADINGS.tls}</h4>
            {tlsMaxVersionHttp3Warning && (
              <p className="full-width http3-policy-issue" role="alert" data-testid="http-tls-max-version-h3-warning">
                {tlsMaxVersionHttp3Warning}
              </p>
            )}
            <div className="form-grid">
              <label data-catalog-path="config.http.tls.min_version"><span>{runtimeConfigFieldDisplayLabel('config.http.tls.min_version')}</span>
                <select aria-label={runtimeConfigFieldDisplayLabel('config.http.tls.min_version')} value={script.config.http?.tls?.min_version || ''}
                  onChange={e => updateField('config.http', { ...script.config.http, tls: { ...script.config.http?.tls, min_version: e.target.value || undefined } })}>
                  <option value="">Default (TLS 1.2)</option>
                  <option value="1.0">TLS 1.0</option><option value="1.1">TLS 1.1</option>
                  <option value="1.2">TLS 1.2</option><option value="1.3">TLS 1.3</option>
                </select></label>
              <label data-catalog-path="config.http.tls.max_version"><span>{runtimeConfigFieldDisplayLabel('config.http.tls.max_version')}</span>
                <select aria-label={runtimeConfigFieldDisplayLabel('config.http.tls.max_version')} value={script.config.http?.tls?.max_version || ''}
                  onChange={e => updateField('config.http', { ...script.config.http, tls: { ...script.config.http?.tls, max_version: e.target.value || undefined } })}>
                  <option value="">Default (TLS 1.3)</option>
                  <option value="1.0">TLS 1.0</option><option value="1.1">TLS 1.1</option>
                  <option value="1.2">TLS 1.2</option><option value="1.3">TLS 1.3</option>
                </select></label>
              <div className="runtime-field-with-tip" data-catalog-path="config.http.tls.client_cert_file">
                <div className="field-label-with-help">
                  <label htmlFor={clientCertInputId}>{runtimeConfigFieldDisplayLabel('config.http.tls.client_cert_file')}</label>
                  <FieldHelpTip label="About generator certificate paths" title="Certificate path resolution">
                    Certificate paths resolve on the generator host running the VUsers, not in the browser.
                  </FieldHelpTip>
                </div>
                <input id={clientCertInputId} type="text" value={script.config.http?.tls?.client_cert_file || ''} placeholder="/etc/apexload/certs/client.pem"
                  onChange={e => updateField('config.http', { ...script.config.http, tls: { ...script.config.http?.tls, client_cert_file: e.target.value || undefined } })} />
              </div>
              <label data-catalog-path="config.http.tls.client_key_file"><span>{runtimeConfigFieldDisplayLabel('config.http.tls.client_key_file')}</span>
                <input type="text" value={script.config.http?.tls?.client_key_file || ''} placeholder="/etc/apexload/certs/client.key"
                  onChange={e => updateField('config.http', { ...script.config.http, tls: { ...script.config.http?.tls, client_key_file: e.target.value || undefined } })} /></label>
              <label data-catalog-path="config.http.tls.ca_cert_file"><span>{runtimeConfigFieldDisplayLabel('config.http.tls.ca_cert_file')}</span>
                <input type="text" value={script.config.http?.tls?.ca_cert_file || ''} placeholder="/etc/apexload/certs/ca.pem"
                  onChange={e => updateField('config.http', { ...script.config.http, tls: { ...script.config.http?.tls, ca_cert_file: e.target.value || undefined } })} /></label>
              <div className="runtime-checkbox-list">
                <label className="checkbox-label" data-catalog-path="config.http.tls.insecure_skip_verify">
                  <input type="checkbox" checked={script.config.http?.tls?.insecure_skip_verify || false}
                    onChange={e => updateField('config.http', { ...script.config.http, tls: { ...script.config.http?.tls, insecure_skip_verify: e.target.checked } })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.http.tls.insecure_skip_verify')}</span>
                </label>
              </div>
            </div>
          </div>}
            </>
          {showTab('proxy') && (
            <div
              id="http-transport-panel-proxy"
              className="settings-sub-group http-transport-tab-panel"
              role="group"
              aria-labelledby="http-transport-heading-proxy"
              hidden={panelHidden('proxy')}
            >
              <h4 id="http-transport-heading-proxy" className={subHeadingClassName}>{HTTP_TRANSPORT_PANEL_HEADINGS.proxy}</h4>
              <div className="form-grid">
                <label data-catalog-path="config.http.proxy_mode">
                  <span>Proxy mode</span>
                  <select aria-label="Proxy mode" value={storedUnknownProxyMode || normalizedProxyMode(script.config.http?.proxy_mode)}
                    onChange={e => selectProxyMode(e.target.value)}>
                    <option value="">{unsetProxyModeLabel(Boolean(script.config.http?.proxy?.url?.trim()), proxyModeFleetDefault)}</option>
                    {storedUnknownProxyMode && <option value={storedUnknownProxyMode}>Unknown ({storedUnknownProxyMode})</option>}
                    {PROXY_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                  {storedUnknownProxyMode && <small className="cell-muted" data-unknown-proxy-mode-note>The engine does not know this mode and uses no proxy. Choose another option to replace it.</small>}
                </label>
                {(httpProxyMode === 'pac' || Boolean(script.config.http?.proxy?.pac_url)) && (
                  <label className="full-width" data-catalog-path="config.http.proxy.pac_url"><span>{runtimeConfigFieldDisplayLabel('config.http.proxy.pac_url')}</span><input value={script.config.http?.proxy?.pac_url || ''} onChange={e => updateField('config.http', { ...script.config.http, proxy: { ...script.config.http?.proxy, pac_url: e.target.value } })} placeholder="https://proxy.example/config.pac" /></label>
                )}
                {(httpProxyMode === 'custom' || Boolean(script.config.http?.proxy?.url)) && (
                  <label className="full-width" data-catalog-path="config.http.proxy.url"><span>{runtimeConfigFieldDisplayLabel('config.http.proxy.url')}</span>
                    <input value={script.config.http?.proxy?.url || ''} placeholder="http://proxy.example.test:8080"
                      onChange={e => updateField('config.http', { ...script.config.http, proxy: { ...script.config.http?.proxy, url: e.target.value } })} /></label>
                )}
                {httpProxyMode === 'custom' && (
                  <>
                    <label data-catalog-path="config.http.proxy.username"><span>Proxy username</span>
                      <input value={script.config.http?.proxy?.username || ''}
                        onChange={e => updateField('config.http', { ...script.config.http, proxy: { ...script.config.http?.proxy, username: e.target.value } })} /></label>
                    <div className="runtime-field-with-tip" data-catalog-path="config.http.proxy.password">
                      <label htmlFor={proxyPasswordId}>Proxy password</label>
                      <div className="runtime-secret-input-row">
                        <input id={proxyPasswordId} type={showProxyPassword ? 'text' : 'password'} value={script.config.http?.proxy?.password || ''}
                          onChange={e => updateField('config.http', { ...script.config.http, proxy: { ...script.config.http?.proxy, password: e.target.value } })} />
                        <button type="button" className="btn btn-sm btn-ghost" aria-label={showProxyPassword ? 'Hide proxy password' : 'Show proxy password'} onClick={() => setShowProxyPassword(s => !s)}>
                          {showProxyPassword ? 'Hide' : 'Show'}
                        </button>
                      </div>
                    </div>
                  </>
                )}
                {(httpProxyMode === 'custom' || Boolean(script.config.http?.proxy?.no_proxy?.length)) && (
                  <label className="full-width" data-catalog-path="config.http.proxy.no_proxy"><span>{runtimeConfigFieldDisplayLabel('config.http.proxy.no_proxy')}</span>
                    <ParsedDraftTextarea rows={3} value={script.config.http?.proxy?.no_proxy} parse={parseLineList} format={formatLineList} placeholder={'localhost\n*.internal.example.com'}
                    onValue={noProxy => updateField('config.http', { ...script.config.http, proxy: { ...script.config.http?.proxy, no_proxy: noProxy } })} /></label>
                )}
              </div>
              {[
                ...scriptInactiveProxyCredentialNotes(script, 'http'),
                ...(browserTransportTabVisible ? [] : scriptInactiveProxyCredentialNotes(script, 'browser')),
              ].map(note => <p key={note} className="new-test-inline-note" data-inactive-proxy-credential-note>{note}</p>)}
            </div>
          )}
          {runtimeSectionIsActive('http') && (
            <>
          {showTab('authentication') && <div
            id="http-transport-panel-authentication"
            className="settings-sub-group http-transport-tab-panel"
            role="group"
            aria-labelledby="http-transport-heading-authentication"
            hidden={panelHidden('authentication')}
          >
            <h4 id="http-transport-heading-authentication" className={subHeadingClassName}>{HTTP_TRANSPORT_PANEL_HEADINGS.authentication}</h4>
            <div className="form-grid">
              <label data-catalog-path="config.http.auth.type"><span>{runtimeConfigFieldDisplayLabel('config.http.auth.type')}</span>
                <select aria-label={runtimeConfigFieldDisplayLabel('config.http.auth.type')} value={script.config.http?.auth?.type || ''}
                  onChange={e => updateField('config.http', { ...script.config.http, auth: { ...script.config.http?.auth, type: e.target.value } })}>
                  <option value="">None</option>
                  {AUTH_TYPE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                </select></label>
              {['basic', 'digest', 'ntlm', 'negotiate', 'negotiate_any'].includes(script.config.http?.auth?.type || '') && (
                <>
                  <label data-catalog-path="config.http.auth.username"><span>{runtimeConfigFieldDisplayLabel('config.http.auth.username')}</span>
                    <input aria-label={runtimeConfigFieldDisplayLabel('config.http.auth.username')} value={script.config.http?.auth?.username || ''}
                      onChange={e => updateField('config.http', { ...script.config.http, auth: { ...script.config.http?.auth, username: e.target.value } })} /></label>
                  <div className="runtime-field-with-tip" data-catalog-path="config.http.auth.password">
                    <label htmlFor={authPasswordId}>{runtimeConfigFieldDisplayLabel('config.http.auth.password')}</label>
                    <div className="runtime-secret-input-row">
                      <input id={authPasswordId} type={showAuthPassword ? 'text' : 'password'} value={script.config.http?.auth?.password || ''}
                        onChange={e => updateField('config.http', { ...script.config.http, auth: { ...script.config.http?.auth, password: e.target.value } })} />
                      <button type="button" className="btn btn-sm btn-ghost" aria-label={showAuthPassword ? 'Hide authentication password' : 'Show authentication password'} onClick={() => setShowAuthPassword(s => !s)}>
                        {showAuthPassword ? 'Hide' : 'Show'}
                      </button>
                    </div>
                  </div>
                  {['ntlm', 'negotiate'].includes(script.config.http?.auth?.type || '') && (
                    <label data-catalog-path="config.http.auth.domain"><span>{runtimeConfigFieldDisplayLabel('config.http.auth.domain')}</span>
                      <input aria-label={runtimeConfigFieldDisplayLabel('config.http.auth.domain')} value={script.config.http?.auth?.domain || ''} placeholder="CORP (sent as CORP\user)"
                        onChange={e => updateField('config.http', { ...script.config.http, auth: { ...script.config.http?.auth, domain: e.target.value || undefined } })} /></label>
                  )}
                </>
              )}
              {script.config.http?.auth?.type === 'bearer' && (
                <label className="full-width" data-catalog-path="config.http.auth.token"><span>{runtimeConfigFieldDisplayLabel('config.http.auth.token')}</span>
                  <input value={script.config.http?.auth?.token || ''} placeholder="eyJhbGciOiJIUzI1NiIs..."
                    onChange={e => updateField('config.http', { ...script.config.http, auth: { ...script.config.http?.auth, token: e.target.value } })} /></label>
              )}
              {Boolean(script.config.http?.auth?.type) && (
                <AuthHostsField
                  hosts={script.config.http?.auth?.hosts}
                  onChange={hosts => updateField('config.http', { ...script.config.http, auth: { ...script.config.http?.auth, hosts } })}
                />
              )}
            </div>
          </div>}
          {showTab('browser') && <div
            id="http-transport-panel-browser"
            className="settings-sub-group http-transport-tab-panel"
            role="group"
            aria-labelledby="http-transport-heading-browser"
            hidden={panelHidden('browser')}
          >
            <h4 id="http-transport-heading-browser" className={subHeadingClassName}>{HTTP_TRANSPORT_PANEL_HEADINGS.browser}</h4>
            {/* The catalog files the Playwright settings under five groups; each
                group shows its own (CanonicalSubGroup). */}
            <CanonicalSubGroup group="target_identity" heading="Target & identity">
            <div className="form-grid">
              <label data-catalog-path="config.browser.user_agent">
                <span>{runtimeConfigFieldDisplayLabel('config.browser.user_agent')}</span>
                <input type="text" value={script.config.browser?.user_agent || ''} placeholder="Engine default"
                  onChange={e => updateField('config.browser', { ...script.config.browser, user_agent: e.target.value || undefined })} />
              </label>
              <label data-catalog-path="config.browser.engine">
                <span>{runtimeConfigFieldDisplayLabel('config.browser.engine')}</span>
                <select value={script.config.browser?.engine || 'chromium'}
                  onChange={e => updateField('config.browser', { ...script.config.browser, engine: e.target.value })}>
                  <option value="chromium">Chromium</option>
                  <option value="webkit">WebKit</option>
                </select>
              </label>
              <label data-catalog-path="config.browser.device_profile">
                <span>{runtimeConfigFieldDisplayLabel('config.browser.device_profile')}</span>
                <select value={script.config.browser?.device_profile || ''}
                  onChange={e => {
                    const nextDeviceProfile = e.target.value || undefined
                    const nextProfile = lookupBrowserDeviceProfile(nextDeviceProfile)
                    updateField('config.browser', {
                      ...script.config.browser,
                      device_profile: nextDeviceProfile,
                      engine: nextProfile?.engine || script.config.browser?.engine,
                    })
                  }}>
                  <option value="">Custom viewport</option>
                  {BROWSER_DEVICE_PROFILES.map(profile => <option key={profile.name} value={profile.name}>{formatBrowserDeviceProfileLabel(profile)}</option>)}
                </select>
              </label>
              {browserEngineAdvisory && (
                <div className="browser-config-warning">{browserEngineAdvisory}</div>
              )}
              <label data-catalog-path="config.browser.orientation">
                <span>{runtimeConfigFieldDisplayLabel('config.browser.orientation')}</span>
                <select value={script.config.browser?.orientation || ''}
                  onChange={e => updateField('config.browser', { ...script.config.browser, orientation: e.target.value || undefined })}>
                  <option value="">Profile default</option>
                  <option value="portrait">Portrait</option>
                  <option value="landscape">Landscape</option>
                </select>
              </label>
              <label data-catalog-path="config.browser.system_language"><span>Emulated system language</span><input value={script.config.browser?.system_language || ''} onChange={e => updateField('config.browser', { ...script.config.browser, system_language: e.target.value })} /></label>
   {(['available_screen_width', 'available_screen_height'] as const).map(field => <label key={field} data-catalog-path={`config.browser.${field}`}><span>{field === 'available_screen_width' ? 'Available screen width' : 'Available screen height'}</span><input type="number" min="0" max="8192" value={script.config.browser?.[field] ?? ''} onChange={e => updateField('config.browser', { ...script.config.browser, [field]: Number(e.target.value) })} /></label>)}
              <label data-catalog-path="config.browser.viewport.width"><span>{runtimeConfigFieldDisplayLabel('config.browser.viewport.width')}</span>
                <input type="number" min="0" value={script.config.browser?.viewport?.width ?? ''} placeholder={selectedBrowserProfile ? 'Device profile size' : catalogDefaultPlaceholder('config.browser.viewport.width')}
                  onChange={e => updateField('config.browser', {
                    ...script.config.browser,
                    viewport: {
                      ...script.config.browser?.viewport,
                      width: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                    },
                  })} /></label>
              <label data-catalog-path="config.browser.viewport.height"><span>{runtimeConfigFieldDisplayLabel('config.browser.viewport.height')}</span>
                <input type="number" min="0" value={script.config.browser?.viewport?.height ?? ''} placeholder={selectedBrowserProfile ? 'Device profile size' : catalogDefaultPlaceholder('config.browser.viewport.height')}
                  onChange={e => updateField('config.browser', {
                    ...script.config.browser,
                    viewport: {
                      ...script.config.browser?.viewport,
                      height: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                    },
                  })} /></label>
              <div className="browser-emulation-checkbox-list" aria-label="Browser identity toggles">
                <label data-catalog-path="config.browser.touch_mode" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.touch_mode ?? false}
                    onChange={e => updateField('config.browser', { ...script.config.browser, touch_mode: e.target.checked })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser.touch_mode')}</span>
                </label>
              </div>
              <BrowserGeolocationFields browser={script.config.browser} onChange={browser => updateField('config.browser', browser)} />
            </div>
            </CanonicalSubGroup>
            <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
            <div className="form-grid">
              <label data-catalog-path="config.browser.quic">
                <span>{runtimeConfigFieldDisplayLabel('config.browser.quic')}</span>
                <select value={script.config.browser?.quic || 'auto'}
                  onChange={e => updateField('config.browser', { ...script.config.browser, quic: e.target.value === 'off' ? 'off' : undefined })}>
                  {BROWSER_QUIC_OPTIONS.map(option => <option key={option.value} value={option.value} disabled={option.value === 'off' && selectedBrowserEngine === 'webkit' && script.config.browser?.quic !== 'off'}>{option.label}</option>)}
                </select>
              </label>
              {selectedBrowserEngine === 'webkit' && script.config.browser?.quic === 'off' && (
                <div className="browser-config-warning">WebKit cannot launch with QUIC disabled. Choose Browser default, or switch to Chromium to keep HTTP/3 off.</div>
              )}
            </div>
            </CanonicalSubGroup>
            <CanonicalSubGroup group="security_proxy_auth" heading="Security, proxy & auth">
            <div className="form-grid">
              <div className="browser-emulation-checkbox-list" aria-label="Browser review policy toggles">
                <label data-catalog-path="config.browser.review_policy.allow_reviewed_javascript" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.review_policy?.allow_reviewed_javascript || false}
                    onChange={e => updateField('config.browser', {
                      ...script.config.browser,
                      review_policy: {
                        ...script.config.browser?.review_policy,
                        allow_reviewed_javascript: e.target.checked,
                      },
                    })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser.review_policy.allow_reviewed_javascript')}</span>
                </label>
                <label data-catalog-path="config.browser.review_policy.allow_review_required" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.review_policy?.allow_review_required || false}
                    onChange={e => updateField('config.browser', {
                      ...script.config.browser,
                      review_policy: {
                        ...script.config.browser?.review_policy,
                        allow_review_required: e.target.checked,
                      },
                    })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser.review_policy.allow_review_required')}</span>
                </label>
              </div>
              <BrowserSessionSummary browser={script.config.browser} />
            </div>
            </CanonicalSubGroup>
            <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
            <div className="form-grid">
              <label data-catalog-path="config.browser.slow_mo_ms"><span>{runtimeConfigFieldDisplayLabel('config.browser.slow_mo_ms')}</span>
                <MillisecondsInput valueMs={script.config.browser?.slow_mo_ms} emptyWhenUndefined placeholder="50"
                  onChangeMs={value => updateField('config.browser', { ...script.config.browser, slow_mo_ms: value })} /></label>
              <label data-catalog-path="config.browser.download_resources">
                <span>{runtimeConfigFieldDisplayLabel('config.browser.download_resources')}</span>
                <select value={script.config.browser?.download_resources || ''}
                  onChange={e => updateField('config.browser', { ...script.config.browser, download_resources: e.target.value || undefined })}>
                  <option value="">Default (all non-HTML resources)</option>
                  {BROWSER_DOWNLOAD_RESOURCES_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                </select>
              </label>
              {/* Unset browser cache switches use the engine default (on). */}
              <TriStateField path="config.browser.cache_enabled" value={script.config.browser?.cache_enabled}
                onChange={value => updateField('config.browser', { ...script.config.browser, cache_enabled: value })} />
              <TriStateField path="config.browser.cache_content_urls" value={script.config.browser?.cache_content_urls}
                onChange={value => updateField('config.browser', { ...script.config.browser, cache_content_urls: value })} />
              <div className="browser-emulation-checkbox-list" aria-label="Browser emulation toggles">
                <label data-catalog-path="config.browser.headless" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.headless ?? true}
                    onChange={e => updateField('config.browser', { ...script.config.browser, headless: e.target.checked })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser.headless')}</span>
                </label>
                <label data-catalog-path="config.browser.check_newer_versions" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.check_newer_versions || false}
                    onChange={e => updateField('config.browser', { ...script.config.browser, check_newer_versions: e.target.checked })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser.check_newer_versions')}</span>
                </label>
                <label data-catalog-path="config.browser.new_user_per_iteration" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.new_user_per_iteration || false}
                    onChange={e => updateField('config.browser', { ...script.config.browser, new_user_per_iteration: e.target.checked })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser.new_user_per_iteration')}</span>
                </label>
                {/* Shared with HTTP scripts: the browser maps the new-user pair onto
                    its per-iteration context policy (a new browser context wins). */}
                <label data-catalog-path="config.browser_emulation.cache.new_user_each_iteration" className="checkbox-label">
                  <input type="checkbox" checked={Boolean(script.config.browser_emulation?.cache?.new_user_each_iteration)}
                    onChange={e => updateBrowserEmulationCache({ new_user_each_iteration: e.target.checked || undefined })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser_emulation.cache.new_user_each_iteration')}</span>
                </label>
                <label data-catalog-path="config.browser_emulation.cache.clear_cache_for_new_user" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser_emulation?.cache?.clear_cache_for_new_user ?? true}
                    disabled={!script.config.browser_emulation?.cache?.new_user_each_iteration}
                    onChange={e => updateBrowserEmulationCache({ clear_cache_for_new_user: e.target.checked })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser_emulation.cache.clear_cache_for_new_user')}</span>
                </label>
              </div>
              <HTTPReplayPolicyFields section="browser" value={script.config.http} onChange={patch => updateField('config.http', { ...script.config.http, ...patch })} />
            </div>
            </CanonicalSubGroup>
            <CanonicalSubGroup group="errors_logging_diagnostics" heading="Errors, logging & diagnostics">
            <div className="form-grid">
              <label data-catalog-path="config.browser.capture_screenshots"><span>{runtimeConfigFieldDisplayLabel('config.browser.capture_screenshots')}</span>
                {/* Unset is the engine default: a screenshot only for a failed action. */}
                <select value={script.config.browser?.capture_screenshots || 'on_error'}
                  onChange={e => updateField('config.browser', { ...script.config.browser, capture_screenshots: e.target.value })}>
                  <option value="off">Off</option>
                  <option value="on_error">On error</option>
                  <option value="per_action">Per action</option>
                </select>
              </label>
              <label data-catalog-path="config.browser.har_capture"><span>{runtimeConfigFieldDisplayLabel('config.browser.har_capture')}</span>
                <select value={script.config.browser?.har_capture || 'off'}
                  onChange={e => updateField('config.browser', { ...script.config.browser, har_capture: e.target.value === 'off' ? undefined : e.target.value })}>
                  <option value="off">Off</option>
                  <option value="always">Always</option>
                  <option value="on_error">On error</option>
                  <option value="on_sla_breach">On SLA breach</option>
                  <option value="manual">Manual</option>
                </select>
              </label>
              <IntegerField label="HAR SLA breach threshold" path="config.browser.har_sla_threshold_ms" min={0} max={3600000}
                value={script.config.browser?.har_sla_threshold_ms} placeholder="Unset: no SLA breach"
                onChange={value => updateField('config.browser', { ...script.config.browser, har_sla_threshold_ms: value || undefined })} />
              {script.config.browser?.har_capture === 'on_sla_breach' && !((script.config.browser?.har_sla_threshold_ms ?? 0) > 0) && (
                <p className="full-width browser-config-warning" role="alert" data-testid="browser-har-sla-threshold-missing">
                  On SLA breach keeps a HAR only for a step slower than the HAR SLA breach threshold. Set a threshold above 0 ms, or no HAR is kept.
                </p>
              )}
              <div className="browser-emulation-checkbox-list" aria-label="Browser evidence toggles">
                <label data-catalog-path="config.browser.client_metrics" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.client_metrics ?? false}
                    onChange={e => updateField('config.browser', { ...script.config.browser, client_metrics: e.target.checked })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser.client_metrics')}</span>
                </label>
                <label data-catalog-path="config.browser.capture_document_metrics" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.capture_document_metrics ?? false} aria-describedby="browser-capture-hint"
                    onChange={e => updateField('config.browser', { ...script.config.browser, capture_document_metrics: e.target.checked })} />
                  <span>{runtimeConfigFieldDisplayLabel('config.browser.capture_document_metrics')}</span>
                </label>
                <label data-catalog-path="config.browser.capture_interactions" className="checkbox-label">
                  <input type="checkbox" checked={script.config.browser?.capture_interactions ?? false} aria-describedby="browser-capture-hint"
                    onChange={e => updateField('config.browser', { ...script.config.browser, capture_interactions: e.target.checked })} />
                  <span>Capture interaction evidence</span>
                </label>
              </div>
              <BrowserDiagnosticsFields browser={script.config.browser} onChange={browser => updateField('config.browser', browser)} />
              <p id="browser-capture-hint" className="form-hint full-width">
                Page timings and Web Vitals (TTFB, FCP, LCP, INP, CLS) fill Command Center&apos;s Browser groups panel and the run report&apos;s Browser tab. Interaction evidence records where each gesture landed, never typed values. Both are off by default and need generators that support browser evidence. A scenario or group that sets its own browser runtime settings replaces this script&apos;s, these two included; the run readiness review names any browser group left without page timings.
              </p>
            </div>
            </CanonicalSubGroup>
            <BrowserAccessFields browser={script.config.browser} onChange={browser => updateField('config.browser', browser)} />
            {/* A browser proxy secret stays in the script with no proxy server
                set, ready for one; nothing needs it until then. */}
            {scriptInactiveProxyCredentialNotes(script, 'browser').length > 0 && (
              <CanonicalSubGroup group="security_proxy_auth" className="browser-inactive-proxy-notes">
                {scriptInactiveProxyCredentialNotes(script, 'browser').map(note => <p key={note} className="new-test-inline-note" data-inactive-proxy-credential-note>{note}</p>)}
              </CanonicalSubGroup>
            )}
          </div>}
          {/* The summary follows the fields it sums up; the Playwright browser tab alone has no HTTP settings to sum up. */}
          {!hidePersistentSummary && httpTransportTabs.some(tab => tab !== 'browser' && showTab(tab)) && activeHttpTransportTab !== 'request_defaults' && (
            <div className="http-settings-persistent-summary">
              <strong>Effective HTTP settings</strong>
              <span>{formatHTTPSettingsSummary(
                httpSettingsValue,
                Boolean(script.config.browser_emulation?.cache?.new_user_each_iteration),
              )}</span>
            </div>
          )}
            </>
          )}
        </div>
      )}
    </div>
  )
}
