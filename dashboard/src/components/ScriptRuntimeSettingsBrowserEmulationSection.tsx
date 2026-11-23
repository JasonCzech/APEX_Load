import { useBrowserEmulationCatalog } from '../hooks/useBrowserEmulationCatalog'
import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import { formatBrowserEmulationSummary, getRuntimeProtocolCapabilities, type HTTPTransportTabId } from './scriptEditorRuntimeSettingsModel'
import { scriptHTTPSettingsWriters } from './scriptHttpSettingsWriters'
import { type RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'
import SoapInactiveBadge from './runtime-settings/SoapInactiveBadge'
import './runtime-settings/ScenarioOverrideFields.css'

export interface BrowserEmulationRuntimeSectionProps extends RuntimeSettingsSectionProps {
  /** Opens an HTTP Transport sub-tab (the cache settings link). */
  onSelectHTTPTransportTab: (tab: HTTPTransportTabId) => void
}

/**
 * The Author view's Browser Emulation section (the HTTP replay identity):
 * browser selection, User-Agent, language, and the browser cache simulation.
 * Its dropdowns read the controller's catalog, the one replay resolves
 * User-Agents from (bundled fallback until it loads).
 */
export function BrowserEmulationRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField, onSelectHTTPTransportTab }: BrowserEmulationRuntimeSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const setActiveHTTPTransportTab = onSelectHTTPTransportTab
  const isSoapScript = getRuntimeProtocolCapabilities(script.protocol).soap
  const browserEmulationCatalog = useBrowserEmulationCatalog(true)
  const browserEmulation = script.config.browser_emulation
  const browserEmulationMode = browserEmulation?.mode === 'custom' ? 'custom' : browserEmulation?.mode === 'specific' ? 'specific' : ''
  const browserEmulationCache = browserEmulation?.cache
  const selectedEmulationBrowser = browserEmulationCatalog.browsers.find(browser => browser.type === browserEmulation?.browser_type)
  const updateBrowserEmulation = (patch: Record<string, unknown>) => {
    updateField('config.browser_emulation', { ...(script.config.browser_emulation || {}), ...patch })
  }
  const { httpSettingsValue, updateBrowserEmulationCache } = scriptHTTPSettingsWriters(script, updateField)
  return (
    <div className={`settings-section ${runtimeSectionIsActive('browser_emulation') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('browser_emulation')} onClick={() => selectRuntimeSettingsSection('browser_emulation')}>
        <RuntimeSectionIcon section="browser_emulation" />
        <span className="section-label">Browser emulation</span>
        <span className="section-summary">{formatBrowserEmulationSummary(script.config.browser_emulation)}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('browser_emulation') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('browser_emulation') && (
        <div className="section-body">
          <div className="settings-sub-group">
            <h5>Browser selection</h5>
            <div className="form-grid">
              <div className="runtime-checkbox-list full-width" role="radiogroup" aria-label="Browser selection mode" data-catalog-path="config.browser_emulation.mode">
                <label className="checkbox-label">
                  <input
                    type="radio"
                    name="browser-emulation-mode"
                    checked={browserEmulationMode !== 'custom'}
                    onChange={() => updateBrowserEmulation({ mode: browserEmulation?.browser_type ? 'specific' : undefined, custom_user_agent: undefined })}
                  />
                  <span>Use a specific browser</span>
                </label>
                <label className="checkbox-label">
                  <input
                    type="radio"
                    name="browser-emulation-mode"
                    checked={browserEmulationMode === 'custom'}
                    onChange={() => updateBrowserEmulation({ mode: 'custom', browser_type: undefined, browser_version: undefined, platform: undefined })}
                  />
                  <span>Custom browser</span>
                </label>
              </div>
              <label data-catalog-path="config.browser_emulation.browser_type">
                <span>Browser</span>
                <select
                  value={browserEmulation?.browser_type || ''}
                  disabled={browserEmulationMode === 'custom'}
                  aria-label="Browser type"
                  onChange={e => updateBrowserEmulation({
                    // Only a concrete browser makes the mode "specific"; clearing
                    // it back to Engine default unsets the mode so the section
                    // never saves as specific-without-a-browser (which the backend
                    // validator rejects).
                    mode: e.target.value ? 'specific' : undefined,
                    browser_type: e.target.value || undefined,
                    browser_version: undefined,
                    platform: undefined,
                  })}
                >
                  <option value="">Engine default</option>
                  {browserEmulationCatalog.browsers.map(browser => (
                    <option key={browser.type} value={browser.type}>{browser.label}</option>
                  ))}
                </select>
              </label>
              <label data-catalog-path="config.browser_emulation.browser_version">
                <span>Version</span>
                <select
                  value={browserEmulation?.browser_version || ''}
                  disabled={browserEmulationMode === 'custom' || !selectedEmulationBrowser}
                  aria-label="Browser version"
                  onChange={e => updateBrowserEmulation({ browser_version: e.target.value || undefined })}
                >
                  <option value="">Latest</option>
                  {(selectedEmulationBrowser?.versions || []).map(version => (
                    <option key={version} value={version}>{version}</option>
                  ))}
                </select>
              </label>
              <label data-catalog-path="config.browser_emulation.platform">
                <span>Platform</span>
                <select
                  value={browserEmulation?.platform || ''}
                  disabled={browserEmulationMode === 'custom' || !selectedEmulationBrowser}
                  aria-label="Browser platform"
                  onChange={e => updateBrowserEmulation({ platform: e.target.value || undefined })}
                >
                  <option value="">Browser default</option>
                  {(selectedEmulationBrowser?.platforms || []).map(platform => (
                    <option key={platform} value={platform}>
                      {browserEmulationCatalog.platforms.find(candidate => candidate.id === platform)?.label || platform}
                    </option>
                  ))}
                </select>
              </label>
              <label data-catalog-path="config.browser_emulation.language">
                <span>Language</span>
                <select
                  value={browserEmulation?.language || ''}
                  aria-label="Browser language"
                  onChange={e => updateBrowserEmulation({ language: e.target.value || undefined })}
                >
                  <option value="">Engine default</option>
                  {browserEmulationCatalog.languages.map(language => (
                    <option key={language.tag} value={language.tag}>{language.label}</option>
                  ))}
                </select>
              </label>
              <label data-catalog-path="config.browser_emulation.custom_user_agent" className="full-width">
                <span>Custom User-Agent</span>
                <input
                  value={browserEmulation?.custom_user_agent || ''}
                  disabled={browserEmulationMode !== 'custom'}
                  placeholder="Mozilla/5.0 ..."
                  aria-label="Custom User-Agent"
                  onChange={e => updateBrowserEmulation({ custom_user_agent: e.target.value })}
                />
              </label>
            </div>
          </div>
          <div className="settings-sub-group">
            <div className="sub-header">
              <h5>Browser cache</h5>
              {isSoapScript && (
                <SoapInactiveBadge block="browser_emulation_cache" />
              )}
            </div>
            <div className="http-cache-canonical-note" role="note" data-catalog-path="config.browser_emulation.cache.simulate_cache">
              <span>Cache enablement and per-iteration cleanup are configured in HTTP transport → Session &amp; cache.</span>
              <button type="button" className="link-button runtime-override-action-link" onClick={() => {
                selectRuntimeSettingsSection('http')
                setActiveHTTPTransportTab('session_cache')
              }}>Open Session &amp; cache</button>
            </div>
            <div className="runtime-checkbox-list" aria-label="Browser cache simulation">
              <label data-catalog-path="config.browser_emulation.cache.cache_content_urls" className="checkbox-label checkbox-label-indented">
                <input
                  type="checkbox"
                  checked={browserEmulationCache?.cache_content_urls || false}
                  disabled={!httpSettingsValue.cache_enabled}
                  onChange={e => updateBrowserEmulationCache({ cache_content_urls: e.target.checked })}
                />
                <span>Cache URLs requiring content (HTMLs)</span>
              </label>
              <label data-catalog-path="config.browser_emulation.cache.check_newer_versions" className="checkbox-label checkbox-label-indented">
                <input
                  type="checkbox"
                  checked={browserEmulationCache?.check_newer_versions || false}
                  disabled={!httpSettingsValue.cache_enabled}
                  onChange={e => updateBrowserEmulationCache({ check_newer_versions: e.target.checked })}
                />
                <span>Check for newer versions of stored pages on every visit</span>
              </label>
              <label data-catalog-path="config.browser_emulation.cache.download_non_html_resources" className="checkbox-label">
                <input
                  type="checkbox"
                  checked={browserEmulationCache?.download_non_html_resources || false}
                  onChange={e => updateBrowserEmulationCache({ download_non_html_resources: e.target.checked })}
                />
                <span>Download non-HTML resources</span>
              </label>
              <label data-catalog-path="config.browser_emulation.cache.simulate_prefetch" className="checkbox-label">
                <input
                  type="checkbox"
                  checked={browserEmulationCache?.simulate_prefetch || false}
                  onChange={e => updateBrowserEmulationCache({ simulate_prefetch: e.target.checked })}
                />
                <span>Simulate prefetch and prerender</span>
              </label>
            </div>
            {/* Unset keeps the engine default (clear the cache for each new user). */}
            <label data-catalog-path="config.browser_emulation.cache.clear_cache_for_new_user">
              <span>{runtimeConfigFieldDisplayLabel('config.browser_emulation.cache.clear_cache_for_new_user')}</span>
              <select
                aria-label={runtimeConfigFieldDisplayLabel('config.browser_emulation.cache.clear_cache_for_new_user')}
                value={browserEmulationCache?.clear_cache_for_new_user === undefined ? '' : String(browserEmulationCache.clear_cache_for_new_user)}
                onChange={e => {
                  const cache = { ...(script.config.browser_emulation?.cache || {}) }
                  if (e.target.value === '') delete cache.clear_cache_for_new_user
                  else cache.clear_cache_for_new_user = e.target.value === 'true'
                  updateField('config.browser_emulation', { ...(script.config.browser_emulation || {}), cache })
                }}
              >
                <option value="">Default (clear)</option>
                <option value="true">Enabled</option>
                <option value="false">Disabled</option>
              </select>
              <small className="form-hint">Applies when each iteration simulates a new user (HTTP transport → Session &amp; cache).</small>
            </label>
          </div>
        </div>
      )}
    </div>
  )
}
