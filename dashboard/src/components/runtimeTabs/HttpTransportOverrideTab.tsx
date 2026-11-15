import type { ReactNode } from 'react'

import type { ScenarioRuntimeSettingsDraft } from '../../types'
import type { ScriptActionDefinition } from '../../types/scripts'
import AuthHostsField from '../AuthHostsField'
import { HTTP3ExecutionNote } from '../HTTP3ExecutionNote'
import { HTTPQUICSettingsFields } from '../HTTPQUICSettingsFields'
import { HTTPReplayPolicyFields } from '../HTTPReplayPolicyFields'
import HttpRequestDefaultsEditor, { SocketCompatibilityPanel } from '../HttpRequestDefaultsEditor'
import { http3PolicyIssues, quicPanelDisabledReason } from '../httpQUICModel'
import {
  countHTTPDefaultHeaderErrors,
  countHTTPDefaultHeaders,
  countPinnedCookieErrors,
  countPinnedCookies,
  formatHTTPSettingsSummary,
} from '../httpRequestDefaultsModel'
import { getTlsMaxVersionHttp3Warning } from '../runtime-settings/canonicalRuntimeTaxonomy'
import { editorRuntimeFieldLabel as catalogLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import {
  BROWSER_CAPTURE_SCREENSHOTS_OPTIONS,
  BROWSER_DEVICE_PROFILE_OPTIONS,
  BROWSER_DOWNLOAD_RESOURCES_OPTIONS,
  BROWSER_ENGINE_OPTIONS,
  BROWSER_ORIENTATION_OPTIONS,
  BROWSER_QUIC_OPTIONS,
} from '../runtime-settings/scenarioOverrideOptions'
import { inheritLabel, inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { HTTP_TRANSPORT_PANEL_HEADINGS, type HTTPTransportTabId } from '../scriptEditorRuntimeSettingsModel'
import { applyRuntimeOverrideEdit, resetOverrideField, setOverrideField } from '../runtimeSettingsModel'
import { HttpSoapSpecOverrideFields, type HttpSoapSpecOverrideContext } from './HttpSoapSpecOverrideFields'
import { HTTP_CACHE_PATHS, type RuntimeOverrideTabContext } from './runtimeOverrideTabContext'

type HTTPSettings = NonNullable<ScenarioRuntimeSettingsDraft['http']>
type SOAPSettings = NonNullable<ScenarioRuntimeSettingsDraft['soap']>
type BrowserSettings = NonNullable<ScenarioRuntimeSettingsDraft['browser_config']>
type BrowserEmulationSettings = NonNullable<ScenarioRuntimeSettingsDraft['browser_emulation']>
type WebRuntimeSettings = NonNullable<ScenarioRuntimeSettingsDraft['web_runtime']>

/** The HTTP Transport panels; Browser (Playwright) only for browser groups. */
export type HttpSubTabId = 'request_defaults' | 'session_cache' | 'timeouts' | 'connection' | 'tls' | 'proxy' | 'authentication' | 'browser_emulation'

/** The Author HTTP transport tab each panel mirrors. */
const HTTP_SUBTAB_PANEL: Readonly<Record<HttpSubTabId, HTTPTransportTabId>> = {
  request_defaults: 'request_defaults',
  session_cache: 'session_cache',
  timeouts: 'timeouts',
  connection: 'connection',
  tls: 'tls',
  proxy: 'proxy',
  authentication: 'authentication',
  browser_emulation: 'browser',
}

/** The value at a dot path under `root`, or undefined where a step is missing. */
function pathValue(root: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((node, key) =>
    (node && typeof node === 'object' ? (node as Record<string, unknown>)[key] : undefined), root)
}

export interface HttpTransportOverrideTabProps {
  ctx: RuntimeOverrideTabContext
  /**
   * The HTTP panels to show, each a headed sub-section (a canonical group
   * shows its own: Transport shows connection and timeouts).
   */
  subTabs: readonly HttpSubTabId[]
  /** The focus group's protocol, actions and base URL (undefined on a scope-wide mount). */
  protocol?: string
  scriptActions?: ScriptActionDefinition[]
  scriptBaseURL?: string
  browserApplicable: boolean
  /** Each section this layer runs with, and the one the layers below supply. */
  effectiveHttp: HTTPSettings
  inheritedHttp: HTTPSettings
  effectiveSoap: SOAPSettings
  inheritedSoap: SOAPSettings
  effectiveBrowser: BrowserSettings
  inheritedBrowser: BrowserSettings
  effectiveBrowserEmulation: BrowserEmulationSettings
  inheritedBrowserEmulation: BrowserEmulationSettings
  effectiveWebRuntime: WebRuntimeSettings
  /** The effective HTTP section with the cache toggle read from browser emulation. */
  httpSettingsValue: HTTPSettings
  /** Where the effective HTTP section and socket attributes come from. */
  httpOriginLabel: string
  webOriginLabel: string
  /** This layer's badge label. */
  layerLabel: string
  /** The panel list of this tab's other overrides. */
  children?: ReactNode
}

/**
 * The scenario editor's HTTP Transport tab and its sub-tabs: request
 * defaults, session and cache, connection, timeouts, TLS, proxy,
 * authentication and (for browser groups) the Playwright browser.
 */
export default function HttpTransportOverrideTab({ ctx, subTabs, protocol, scriptActions, scriptBaseURL, browserApplicable, effectiveHttp, inheritedHttp, effectiveSoap, inheritedSoap, effectiveBrowser, inheritedBrowser, effectiveBrowserEmulation, inheritedBrowserEmulation, effectiveWebRuntime, httpSettingsValue, httpOriginLabel, webOriginLabel, layerLabel, children }: HttpTransportOverrideTabProps) {
  const { row, draft, commit, editSection, resetPaths, overridden, overrideValue, boolOverride, stringOverride, triInherited, field } = ctx
  const show = (id: HttpSubTabId) => subTabs.includes(id) && (id !== 'browser_emulation' || browserApplicable)
  const subHeading = (id: HttpSubTabId) => (
    <h4 className="runtime-group-subsection-heading" data-http-subtab={id}>
      {HTTP_TRANSPORT_PANEL_HEADINGS[HTTP_SUBTAB_PANEL[id]]}
      {id === 'request_defaults' && (
        <>
          <span className="http-tab-count">{countHTTPDefaultHeaders(httpSettingsValue)}</span>
          {requestDefaultErrorCount > 0 && <span className="http-tab-error" aria-label={`${requestDefaultErrorCount} request default errors`}>{requestDefaultErrorCount} errors</span>}
        </>
      )}
      {id === 'session_cache' && (
        <>
          <span className="http-tab-count">{countPinnedCookies(httpSettingsValue)}</span>
          {pinnedCookieErrorCount > 0 && <span className="http-tab-error" aria-label={`${pinnedCookieErrorCount} pinned cookie errors`}>{pinnedCookieErrorCount} errors</span>}
        </>
      )}
    </h4>
  )
  const effectiveWebRuntimeForHTTP3 = effectiveWebRuntime
  const patchHttp = (next: Partial<HTTPSettings>) => {
    const leaves: Record<string, unknown> = { ...next }
    // The request-defaults editor folds the default_headers map into the
    // ordered list and clears the map; that clear is an explicit empty map,
    // not a return to the inherited headers (which the list now carries).
    const clearsHeaderMap = Object.prototype.hasOwnProperty.call(next, 'default_headers')
      && next.default_headers === undefined
      && next.default_header_list !== undefined
    if (clearsHeaderMap) delete leaves.default_headers
    // Removing the last header (or pinned cookie) emits both leaves undefined. Over
    // inherited headers that is an explicit empty list, not a reset: a reset would
    // bring every inherited header back.
    const removesEveryHeader = Object.prototype.hasOwnProperty.call(next, 'default_header_list')
      && next.default_header_list === undefined
      && Object.prototype.hasOwnProperty.call(next, 'default_headers')
      && next.default_headers === undefined
      && ((inheritedHttp.default_header_list?.length ?? 0) > 0 || Object.keys(inheritedHttp.default_headers ?? {}).length > 0)
    if (removesEveryHeader) {
      delete leaves.default_header_list
      delete leaves.default_headers
    }
    let updated = applyRuntimeOverrideEdit(row, 'http', leaves)
    if (clearsHeaderMap) updated = setOverrideField(updated, 'http.default_headers', undefined)
    if (removesEveryHeader) {
      updated = setOverrideField(updated, 'http.default_header_list', [])
      updated = setOverrideField(updated, 'http.default_headers', {})
    }
    commit(updated)
  }

  const patchQuic = (next: Record<string, unknown>) => {
    const leaves: Record<string, unknown> = {}
    for (const [key, value] of Object.entries(next)) leaves[key] = value === '' ? undefined : value
    editSection('http.quic', leaves)
  }
  const patchBrowserConfig = (next: Partial<BrowserSettings>) => editSection('browser', next)
  const patchBrowserEmulation = (next: Partial<BrowserEmulationSettings>) => editSection('browser_emulation', next)
  // additional_attributes is one override unit: a layer that sets it replaces
  // the inherited map whole (the run never merges it key by key).
  const effectiveSocketAttributes = effectiveWebRuntimeForHTTP3.additional_attributes ?? {}
  const requestDefaultErrorCount = countHTTPDefaultHeaderErrors(httpSettingsValue)
  const pinnedCookieErrorCount = countPinnedCookieErrors(httpSettingsValue)
  const patchHTTPSettings = (next: Partial<HTTPSettings>) => {
    if (!Object.prototype.hasOwnProperty.call(next, 'cache_enabled') || effectiveBrowserEmulation.cache?.simulate_cache === undefined) {
      patchHttp(next)
      return
    }
    // Browser emulation's simulate_cache is the canonical cache switch once it
    // is set, so the HTTP cache toggle writes both.
    const cachePatch = next.cache_enabled
      ? { simulate_cache: true }
      : {
          simulate_cache: false,
          cache_content_urls: undefined,
          check_newer_versions: undefined,
        }
    let updated = applyRuntimeOverrideEdit(row, 'http', next as Record<string, unknown>)
    updated = applyRuntimeOverrideEdit(updated, 'browser_emulation', { cache: cachePatch })
    commit(updated)
  }

  const browserBoolValue = (a?: boolean, b?: boolean): string => {
    const value = a ?? b
    return value === undefined ? '' : value ? 'true' : 'false'
  }
  const tlsMaxVersionWarning = getTlsMaxVersionHttp3Warning(effectiveHttp.version, effectiveHttp.tls?.max_version, protocol)
  const patchAuth = (next: Partial<NonNullable<NonNullable<ScenarioRuntimeSettingsDraft['http']>['auth']>>) => {
    patchHttp({ auth: next })
  }

  // The HTTP fields the shared spec control renders (httpSoapOverrideFieldSpecs):
  // the lower layers' value comes from the materialized inherited section, as
  // every other HTTP control reads it.
  const inheritedHttpSoap = { http: inheritedHttp, soap: inheritedSoap }
  const effectiveHttpSoap = { http: effectiveHttp, soap: effectiveSoap }
  const httpSpecContext: HttpSoapSpecOverrideContext = {
    overridden,
    overrideValue,
    boolOverride,
    stringOverride,
    triInherited: (path, inheritedValue, effectiveValue) => triInherited(path, inheritedValue, effectiveValue),
    inheritedAt: path => pathValue(inheritedHttpSoap, path),
    effectiveAt: path => pathValue(effectiveHttpSoap, path),
    setPath: (path, value) => commit(value === undefined ? resetOverrideField(row, path) : setOverrideField(row, path, value)),
    setExplicitEmpty: path => commit(setOverrideField(row, path, '')),
    renderField: (path, label, control) => field(path, label, control),
    // Each iteration starts a new user, which already clears the cookie jar.
    disabled: path => path === 'http.clear_cookies_per_iteration' && Boolean(effectiveBrowserEmulation.cache?.new_user_each_iteration),
  }
  return (
    <>
      <div className="http-settings-persistent-summary" role="status">
        <strong>Effective HTTP settings</strong>
        <span>{formatHTTPSettingsSummary(
          httpSettingsValue,
          Boolean(effectiveBrowserEmulation.cache?.new_user_each_iteration),
        )}</span>
        <span className="http-setting-origin">{httpOriginLabel}</span>
      </div>

      <div className="http-transport-tab-panel">
        {show('request_defaults') && (
          <section className="http-transport-subsection" data-http-subtab-panel="request_defaults">
            {subHeading('request_defaults')}
            <HttpRequestDefaultsEditor
              actions={scriptActions}
              newUserEachIteration={Boolean(effectiveBrowserEmulation.cache?.new_user_each_iteration)}
              onChange={patchHTTPSettings}
              onNewUserEachIterationChange={enabled => patchBrowserEmulation({ cache: { new_user_each_iteration: enabled } })}
              originLabel={httpOriginLabel}
              hideBooleanPolicyControls
              section="request"
              value={httpSettingsValue}
            />
            <div className="scenario-browser-grid" aria-label="Trace context overrides">
              <HttpSoapSpecOverrideFields tab="request_defaults" ctx={httpSpecContext} />
            </div>
          </section>
        )}
        {show('session_cache') && (
          <section className="http-transport-subsection" data-http-subtab-panel="session_cache">
            {subHeading('session_cache')}
            <>
            <HttpRequestDefaultsEditor
              actions={scriptActions}
              newUserEachIteration={Boolean(effectiveBrowserEmulation.cache?.new_user_each_iteration)}
              onChange={patchHTTPSettings}
              onNewUserEachIterationChange={enabled => patchBrowserEmulation({ cache: { new_user_each_iteration: enabled } })}
              originLabel={draft.http ? layerLabel : 'Inherited'}
              hideBooleanPolicyControls
              section="session"
              value={httpSettingsValue}
            />
            <div className="scenario-browser-grid" aria-label="Cookie jar and cache overrides">
              <HttpSoapSpecOverrideFields tab="session_cache" ctx={httpSpecContext} />
              {field('http.cache_enabled', catalogLabel('http.cache_enabled'), (
                <TriStateOverrideSelect
                  label={catalogLabel('http.cache_enabled')}
                  value={boolOverride('browser_emulation.cache.simulate_cache') ?? boolOverride('http.cache_enabled')}
                  inheritedValue={triInherited([...HTTP_CACHE_PATHS], Boolean(inheritedBrowserEmulation.cache?.simulate_cache ?? inheritedHttp.cache_enabled), Boolean(effectiveBrowserEmulation.cache?.simulate_cache ?? effectiveHttp.cache_enabled))}
                  onChange={next => (next === undefined ? resetPaths(...HTTP_CACHE_PATHS) : patchHTTPSettings({ cache_enabled: next }))}
                />
              ), false, () => resetPaths(...HTTP_CACHE_PATHS), [HTTP_CACHE_PATHS[1]])}
            </div>
            <div className="scenario-browser-grid"><HTTPReplayPolicyFields section="session" value={draft.http} inherited={inheritedHttp} onChange={patchHttp} /></div>
            </>
          </section>
        )}
        {show('timeouts') && (
          <section className="http-transport-subsection" data-http-subtab-panel="timeouts">
            {subHeading('timeouts')}
            <div className="scenario-browser-grid">
              <HTTPReplayPolicyFields section="timeouts" value={draft.http} inherited={inheritedHttp} onChange={patchHttp} />
              <p className="form-hint full-width">Timeouts are at least 1 ms; clearing a timeout (or entering 0) returns it to the inherited value.</p>
              <HttpSoapSpecOverrideFields tab="timeouts" ctx={httpSpecContext} />
            </div>
          </section>
        )}
        {show('connection') && (
          <section className="http-transport-subsection" data-http-subtab-panel="connection">
            {subHeading('connection')}
            <div className="scenario-browser-grid">
              <HTTPReplayPolicyFields section="connection" value={draft.http} inherited={inheritedHttp} onChange={patchHttp} />
              <HttpSoapSpecOverrideFields tab="connection" ctx={httpSpecContext} after={{
                'http.version': (
                  <>
                    {http3PolicyIssues(effectiveHttp.version, { http: effectiveHttp, web: effectiveWebRuntimeForHTTP3, target: scriptBaseURL }).map(issue => <p key={issue} className="http3-policy-issue" role="alert">{issue}</p>)}
                    <div className="form-hint">
                      Inherit uses the next configured layer; an effective empty value auto-negotiates. Explicit versions are exact, and required HTTP/2 never falls back to HTTP/1.1.
                      <HTTP3ExecutionNote policy={effectiveHttp.version} />
                    </div>
                    <HTTPQUICSettingsFields value={draft.http?.quic} inherited={inheritedHttp.quic}
                      disabledReason={quicPanelDisabledReason(effectiveHttp, effectiveWebRuntimeForHTTP3)}
                      onChange={patch => patchQuic(patch as Record<string, unknown>)} />
                  </>
                ),
              }} />
              <details className="http-advanced-options">
                <summary>Advanced connection guidance</summary>
                <p>Connection-specific headers require exact HTTP/1.1. Unsupported imported socket options remain review-only compatibility metadata.</p>
              </details>
              <SocketCompatibilityPanel
                additionalAttributes={effectiveSocketAttributes}
                originLabel={webOriginLabel}
              />
            </div>
          </section>
        )}
        {show('tls') && (
          <section className="http-transport-subsection" data-http-subtab-panel="tls">
            {subHeading('tls')}
            <>
              <div className="scenario-browser-grid">
                <HttpSoapSpecOverrideFields tab="tls" ctx={httpSpecContext} after={{
                  'http.tls.max_version': tlsMaxVersionWarning && <p className="http3-policy-issue" role="alert" data-testid="tls-max-version-http3-warning">{tlsMaxVersionWarning}</p>,
                }} />
              </div>
              <p className="form-hint">Skipping TLS verification does not validate the server certificate (test environments only).</p>
            </>
          </section>
        )}
        {show('proxy') && (
          <section className="http-transport-subsection" data-http-subtab-panel="proxy">
            {subHeading('proxy')}
            <div className="scenario-browser-grid">
              <HttpSoapSpecOverrideFields tab="proxy" ctx={httpSpecContext} />
            </div>
          </section>
        )}
        {show('authentication') && (
          <section className="http-transport-subsection" data-http-subtab-panel="authentication">
            {subHeading('authentication')}
            <div className="scenario-browser-grid">
              <HttpSoapSpecOverrideFields tab="authentication" ctx={httpSpecContext} />
              {field('http.auth.hosts', catalogLabel('http.auth.hosts'), (
                <AuthHostsField
                  hosts={effectiveHttp.auth?.hosts}
                  // Clearing the list over inherited hosts sends credentials to every host.
                  onChange={hosts => (hosts === undefined && !(inheritedHttp.auth?.hosts?.length) ? resetPaths('http.auth.hosts') : patchAuth({ hosts: hosts ?? [] }))}
                />
              ), true)}
            </div>
          </section>
        )}
        {show('browser_emulation') && (
          <section className="http-transport-subsection" data-http-subtab-panel="browser_emulation">
            {subHeading('browser_emulation')}
            <>
              <div className="scenario-browser-grid">
                {field('browser.device_profile', catalogLabel('browser.device_profile'), (
                <label>
                  <span>{catalogLabel('browser.device_profile')}</span>
                  <select className="settings-input" value={draft.browser_config?.device_profile ?? draft.browser?.device_profile ?? ''} onChange={event => patchBrowserConfig({ device_profile: event.target.value || undefined })}>
                    <option value="">{inheritLabel(inheritedBrowser.device_profile)}</option>
                    {BROWSER_DEVICE_PROFILE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
                ))}
                {field('browser.orientation', catalogLabel('browser.orientation'), (
                <label>
                  <span>{catalogLabel('browser.orientation')}</span>
                  <select className="settings-input" value={draft.browser_config?.orientation ?? draft.browser?.orientation ?? ''} onChange={event => patchBrowserConfig({ orientation: event.target.value || undefined })}>
                    <option value="">{inheritLabel(inheritedBrowser.orientation)}</option>
                    {BROWSER_ORIENTATION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
                ))}
                {field('browser.headless', catalogLabel('browser.headless'), (
                <label>
                  <span>{catalogLabel('browser.headless')}</span>
                  <select className="settings-input" value={browserBoolValue(draft.browser_config?.headless, draft.browser?.headless)} onChange={event => patchBrowserConfig({ headless: event.target.value === '' ? undefined : event.target.value === 'true' })}>
                    <option value="">{inheritLabel(inheritedBrowser.headless === undefined ? undefined : inheritedBrowser.headless ? 'Headless' : 'Headed')}</option>
                    <option value="true">Headless</option>
                    <option value="false">Headed</option>
                  </select>
                </label>
                ))}
                {field('browser.touch_mode', catalogLabel('browser.touch_mode'), (
                <label>
                  <span>{catalogLabel('browser.touch_mode')}</span>
                  <select className="settings-input" value={browserBoolValue(draft.browser_config?.touch_mode, draft.browser?.touch_mode)} onChange={event => patchBrowserConfig({ touch_mode: event.target.value === '' ? undefined : event.target.value === 'true' })}>
                    <option value="">{inheritLabel(inheritedBrowser.touch_mode === undefined ? undefined : inheritedBrowser.touch_mode ? 'Enabled' : 'Disabled')}</option>
                    <option value="true">Enabled</option>
                    <option value="false">Disabled</option>
                  </select>
                </label>
                ))}
                {field('browser.engine', catalogLabel('browser.engine'), (
                <label>
                  <span>{catalogLabel('browser.engine')}</span>
                  <select className="settings-input" value={draft.browser_config?.engine || ''} onChange={event => patchBrowserConfig({ engine: event.target.value || undefined })}>
                    <option value="">{inheritLabel(inheritedBrowser.engine)}</option>
                    {BROWSER_ENGINE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                    {/* Script validation accepts only Chromium and WebKit; a stored Firefox override stays visible so it can be changed. */}
                    {draft.browser_config?.engine && !BROWSER_ENGINE_OPTIONS.some(option => option.value === draft.browser_config?.engine) && (
                      <option value={draft.browser_config.engine}>{`Unsupported engine (${draft.browser_config.engine})`}</option>
                    )}
                  </select>
                </label>
                ))}
                {field('browser.user_agent', catalogLabel('browser.user_agent'), <label><span>{catalogLabel('browser.user_agent')}</span><input className="settings-input" type="text" value={draft.browser_config?.user_agent || ''} onChange={event => patchBrowserConfig({ user_agent: event.target.value || undefined })} placeholder={inh(inheritedBrowser.user_agent)} /></label>)}
                {field('browser.slow_mo_ms', catalogLabel('browser.slow_mo_ms'), <label><span>{catalogLabel('browser.slow_mo_ms')}</span><input className="settings-input" type="number" min={0} value={draft.browser_config?.slow_mo_ms ?? ''} onChange={event => patchBrowserConfig({ slow_mo_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedBrowser.slow_mo_ms)} /></label>)}
                {field('browser.system_language', catalogLabel('browser.system_language'), <label><span>{catalogLabel('browser.system_language')}</span><input className="settings-input" value={draft.browser_config?.system_language || ''} onChange={event => patchBrowserConfig({system_language: event.target.value || undefined})} placeholder={inh(inheritedBrowser.system_language)} /></label>)}
                {(['available_screen_width', 'available_screen_height'] as const).map(leaf => field(`browser.${leaf}`, leaf === 'available_screen_width' ? 'Available screen width' : 'Available screen height', <label><span>{leaf === 'available_screen_width' ? 'Available screen width' : 'Available screen height'}</span><input className="settings-input" type="number" min={0} max={8192} value={draft.browser_config?.[leaf] ?? ''} onChange={event => patchBrowserConfig({ [leaf]: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedBrowser[leaf])} /></label>))}
                {field('browser.viewport.width', catalogLabel('browser.viewport.width'), <label><span>{catalogLabel('browser.viewport.width')}</span><input className="settings-input" type="number" min={0} value={draft.browser_config?.viewport?.width ?? ''} onChange={event => patchBrowserConfig({ viewport: { width: event.target.value === '' ? undefined : Number(event.target.value) } })} placeholder={inh(inheritedBrowser.viewport?.width)} /></label>)}
                {field('browser.viewport.height', catalogLabel('browser.viewport.height'), <label><span>{catalogLabel('browser.viewport.height')}</span><input className="settings-input" type="number" min={0} value={draft.browser_config?.viewport?.height ?? ''} onChange={event => patchBrowserConfig({ viewport: { height: event.target.value === '' ? undefined : Number(event.target.value) } })} placeholder={inh(inheritedBrowser.viewport?.height)} /></label>)}
                {field('browser.capture_screenshots', catalogLabel('browser.capture_screenshots'), (
                <label>
                  <span>{catalogLabel('browser.capture_screenshots')}</span>
                  <select className="settings-input" value={draft.browser_config?.capture_screenshots || ''} onChange={event => patchBrowserConfig({ capture_screenshots: event.target.value || undefined })}>
                    <option value="">{inheritLabel(inheritedBrowser.capture_screenshots)}</option>
                    {BROWSER_CAPTURE_SCREENSHOTS_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
                ))}
                {field('browser.download_resources', catalogLabel('browser.download_resources'), (
                <label>
                  <span>{catalogLabel('browser.download_resources')}</span>
                  <select className="settings-input" value={draft.browser_config?.download_resources || ''} onChange={event => patchBrowserConfig({ download_resources: event.target.value || undefined })}>
                    <option value="">{inheritLabel(inheritedBrowser.download_resources)}</option>
                    {BROWSER_DOWNLOAD_RESOURCES_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
                ))}
                {field('browser.quic', catalogLabel('browser.quic'), (
                <label>
                  <span>{catalogLabel('browser.quic')}</span>
                  <select className="settings-input" value={draft.browser_config?.quic || ''} onChange={event => patchBrowserConfig({ quic: event.target.value === 'auto' || event.target.value === 'off' ? event.target.value : undefined })}>
                    <option value="">{inheritedBrowser.quic === 'off' ? 'Inherit (off)' : 'Inherit (browser default)'}</option>
                    {BROWSER_QUIC_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
                ))}
                {effectiveBrowser.engine === 'webkit' && effectiveBrowser.quic === 'off' && (
                  <div className="form-hint">WebKit cannot launch with QUIC disabled. Choose Browser default, or another engine to keep HTTP/3 off.</div>
                )}
              </div>
              <div className="scenario-option-grid">
                <label className={`scenario-option-card ${effectiveBrowser.client_metrics ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.client_metrics)} onChange={event => patchBrowserConfig({ client_metrics: event.target.checked })} />
                  <div><strong>Client metrics</strong><span>Collect browser client-side metrics.</span></div>
                </label>
                <label className={`scenario-option-card ${effectiveBrowser.capture_document_metrics ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.capture_document_metrics)} onChange={event => patchBrowserConfig({ capture_document_metrics: event.target.checked })} />
                  <div><strong>Page timings and Web Vitals</strong><span>TTFB, FCP, LCP, INP and CLS per page, for Command Center and the report&apos;s Browser tab. Needs generators that support browser evidence.</span></div>
                </label>
                <label className={`scenario-option-card ${effectiveBrowser.capture_interactions ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.capture_interactions)} onChange={event => patchBrowserConfig({ capture_interactions: event.target.checked })} />
                  <div><strong>Interaction evidence</strong><span>Where each click and gesture landed, never typed values, for the report&apos;s Browser tab.</span></div>
                </label>
                <label className={`scenario-option-card ${effectiveBrowser.cache_enabled ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.cache_enabled)} onChange={event => patchBrowserConfig({ cache_enabled: event.target.checked })} />
                  <div><strong>Cache enabled</strong><span>Allow the browser cache during replay.</span></div>
                </label>
                <label className={`scenario-option-card ${effectiveBrowser.cache_content_urls ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.cache_content_urls)} onChange={event => patchBrowserConfig({ cache_content_urls: event.target.checked })} />
                  <div><strong>Cache content URLs</strong><span>Cache static content URLs.</span></div>
                </label>
                <label className={`scenario-option-card ${effectiveBrowser.check_newer_versions ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.check_newer_versions)} onChange={event => patchBrowserConfig({ check_newer_versions: event.target.checked })} />
                  <div><strong>Check newer versions</strong><span>Check for newer resource versions.</span></div>
                </label>
                <label className={`scenario-option-card ${effectiveBrowser.new_user_per_iteration ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.new_user_per_iteration)} onChange={event => patchBrowserConfig({ new_user_per_iteration: event.target.checked })} />
                  <div><strong>New user per iteration</strong><span>Start each iteration with a fresh browser profile.</span></div>
                </label>
                <label className={`scenario-option-card ${effectiveBrowser.review_policy?.allow_reviewed_javascript ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.review_policy?.allow_reviewed_javascript)} onChange={event => patchBrowserConfig({ review_policy: { allow_reviewed_javascript: event.target.checked } })} />
                  <div><strong>Allow reviewed JavaScript</strong><span>Permit JavaScript steps that passed review.</span></div>
                </label>
                <label className={`scenario-option-card ${effectiveBrowser.review_policy?.allow_review_required ? 'selected' : ''}`}>
                  <input type="checkbox" checked={Boolean(effectiveBrowser.review_policy?.allow_review_required)} onChange={event => patchBrowserConfig({ review_policy: { allow_review_required: event.target.checked } })} />
                  <div><strong>Allow review-required</strong><span>Permit steps still pending review.</span></div>
                </label>
              </div>
            </>
          </section>
        )}
        {children}
      </div>
    </>
  )
}
