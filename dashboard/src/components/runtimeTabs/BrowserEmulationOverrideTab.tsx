import type { ReactNode } from 'react'

import type { ScenarioRuntimeSettingsDraft } from '../../types'
import type { BrowserEmulationCatalog } from '../../types/scripts'
import { editorRuntimeFieldLabel as catalogLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { BROWSER_EMULATION_MODE_OPTIONS } from '../runtime-settings/scenarioOverrideOptions'
import { runtimeFieldEffectiveDefault } from '../runtime-settings/runtimeEffectiveDefaults'
import { inheritLabel, inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import SoapInactiveBadge from '../runtime-settings/SoapInactiveBadge'
import type { RuntimeOverrideTabContext } from './runtimeOverrideTabContext'

type HTTPSettings = NonNullable<ScenarioRuntimeSettingsDraft['http']>
type BrowserEmulationSettings = NonNullable<ScenarioRuntimeSettingsDraft['browser_emulation']>

/** The browser cache simulation switches (LoadRunner's Browser Emulation cache checkboxes). */
const BROWSER_CACHE_SWITCHES: ReadonlyArray<{ key: 'cache_content_urls' | 'check_newer_versions' | 'download_non_html_resources' | 'simulate_prefetch'; label: string; needsCache: boolean }> = [
  { key: 'cache_content_urls', label: 'Cache URLs requiring content (HTMLs)', needsCache: true },
  { key: 'check_newer_versions', label: 'Check for newer versions of stored pages on every visit', needsCache: true },
  { key: 'download_non_html_resources', label: 'Download non-HTML resources', needsCache: false },
  { key: 'simulate_prefetch', label: 'Simulate prefetch and prerender', needsCache: false },
]

const BROWSER_IDENTITY_LEAVES = ['mode', 'browser_type', 'browser_version', 'platform', 'custom_user_agent'] as const
type BrowserIdentityLeaf = (typeof BROWSER_IDENTITY_LEAVES)[number]
/** Mode select value for a mode this group overrides to empty (Browser > Engine default). */
const ENGINE_DEFAULT_MODE_OPTION = '__engine_default__'

export interface BrowserEmulationOverrideTabProps {
  ctx: RuntimeOverrideTabContext
  /** The controller's browser catalog (bundled fallback until it loads), the one replay resolves User-Agents from. */
  catalog: BrowserEmulationCatalog
  /** The browser emulation this layer runs with, and the one the layers below supply. */
  effective: BrowserEmulationSettings
  inherited: BrowserEmulationSettings
  /** The effective HTTP section with the cache toggle read from browser emulation. */
  httpSettingsValue: HTTPSettings
  /** Clears this layer's browser emulation override. */
  onClearOverride: () => void
  /** Opens HTTP Transport → Session & Cache, where the cache switch lives. */
  onOpenSessionCache: () => void
  /** Every protocol of the mount is SOAP: the browser cache simulation does not act on its POST XML requests. */
  soapOnly?: boolean
  /** The panel list of this tab's other overrides. */
  children?: ReactNode
}

/**
 * The scenario editor's Browser Emulation tab (the HTTP replay identity):
 * browser selection, User-Agent, language, and the browser cache simulation.
 */
export default function BrowserEmulationOverrideTab({ ctx, catalog, effective, inherited, httpSettingsValue, onClearOverride, onOpenSessionCache, soapOnly, children }: BrowserEmulationOverrideTabProps) {
  const { draft, editSection, resetPaths, overridden, boolOverride, triInherited, field } = ctx
  const browserEmulationCatalog = catalog
  const effectiveBrowserEmulation = effective
  const inheritedBrowserEmulation = inherited
  const selectedEmulationBrowser = browserEmulationCatalog.browsers.find(
    browser => browser.type === effectiveBrowserEmulation.browser_type,
  )
  // An effective version or platform the selected browser does not offer (a lower
  // layer changed its browser under this group's pick) is shown as itself, marked
  // unavailable, rather than as 'Latest' / 'Browser default'.
  const unavailableEmulationVersion = selectedEmulationBrowser && effectiveBrowserEmulation.browser_version
    && !(selectedEmulationBrowser.versions || []).includes(effectiveBrowserEmulation.browser_version)
    ? effectiveBrowserEmulation.browser_version
    : ''
  const unavailableEmulationPlatform = selectedEmulationBrowser && effectiveBrowserEmulation.platform
    && !(selectedEmulationBrowser.platforms || []).includes(effectiveBrowserEmulation.platform)
    ? effectiveBrowserEmulation.platform
    : ''
  const patchBrowserEmulation = (next: Partial<BrowserEmulationSettings>) => editSection('browser_emulation', next)
  // Language > 'Engine default': a lower layer's language (e.g. the script's
  // de-DE) would otherwise come back through a reset, so write an explicit empty
  // whenever something below would supply a value.
  const emptyBrowserEmulationChoice = (field: 'language') =>
    (inheritedBrowserEmulation[field] ? '' : undefined)
  // Version, Platform and Custom User-Agent are only valid together with the mode
  // and browser they were chosen for (the DSL rejects e.g. Safari on android, or a
  // custom User-Agent in specific mode). Editing one alone while the rest is
  // inherited would let a later lower-layer change pair it with another browser,
  // so the edit pins the whole identity at its current effective values. An edit
  // that lands back on exactly the inherited identity inherits it again.
  const patchBrowserIdentityLeaf = (field: 'browser_version' | 'platform' | 'custom_user_agent', value: string) => {
    const identityMode = (emulation: BrowserEmulationSettings) =>
      emulation.mode || (emulation.browser_type ? 'specific' : emulation.custom_user_agent ? 'custom' : '')
    const next: Record<BrowserIdentityLeaf, string> = {
      mode: identityMode(effectiveBrowserEmulation) || (field === 'custom_user_agent' ? 'custom' : 'specific'),
      browser_type: effectiveBrowserEmulation.browser_type || '',
      browser_version: effectiveBrowserEmulation.browser_version || '',
      platform: effectiveBrowserEmulation.platform || '',
      custom_user_agent: effectiveBrowserEmulation.custom_user_agent || '',
      [field]: value,
    }
    const inheritedIdentity: Record<BrowserIdentityLeaf, string> = {
      mode: identityMode(inheritedBrowserEmulation),
      browser_type: inheritedBrowserEmulation.browser_type || '',
      browser_version: inheritedBrowserEmulation.browser_version || '',
      platform: inheritedBrowserEmulation.platform || '',
      custom_user_agent: inheritedBrowserEmulation.custom_user_agent || '',
    }
    if (BROWSER_IDENTITY_LEAVES.every(leaf => next[leaf] === inheritedIdentity[leaf])) {
      resetPaths(...BROWSER_IDENTITY_LEAVES.map(leaf => `browser_emulation.${leaf}`))
      return
    }
    const patch: Partial<BrowserEmulationSettings> = { [field]: value }
    for (const leaf of BROWSER_IDENTITY_LEAVES) {
      if (leaf !== field && !overridden(`browser_emulation.${leaf}`)) (patch as Record<string, string>)[leaf] = next[leaf]
    }
    patchBrowserEmulation(patch)
  }
  const customUserAgentOverridden = overridden('browser_emulation.custom_user_agent')
  // A lower layer in custom mode supplies a User-Agent this group can inherit.
  const inheritedCustomUserAgent = inheritedBrowserEmulation.mode === 'custom' ? inheritedBrowserEmulation.custom_user_agent || '' : ''
  // Mode overridden to empty (after Browser > Engine default) is shown apart from
  // Inherit, so Inherit can be picked to return the identity to the lower layer.
  const modeOverriddenEmpty = overridden('browser_emulation.mode') && !draft.browser_emulation?.mode
  const engineDefaultIdentity: Partial<BrowserEmulationSettings> = { mode: '', browser_type: '', browser_version: '', platform: '', custom_user_agent: '' }
  return (
    <>
      {draft.browser_emulation && (
        <div className="runtime-override-active-banner">
          <span>Overriding the script's browser emulation.</span>
          <button type="button" className="link-button" aria-label="Reset to inherited (browser emulation)" onClick={() => onClearOverride()}>
            Reset to inherited
          </button>
        </div>
      )}
      <div className="scenario-browser-grid">
        {field('browser_emulation.mode', catalogLabel('browser_emulation.mode'), (
        <label>
          <span>Mode</span>
          <select
            className="settings-input"
            value={modeOverriddenEmpty ? ENGINE_DEFAULT_MODE_OPTION : draft.browser_emulation?.mode ?? ''}
            aria-label={catalogLabel('browser_emulation.mode')}
            onChange={event => {
              const mode = event.target.value
              if (mode === ENGINE_DEFAULT_MODE_OPTION) {
                patchBrowserEmulation(engineDefaultIdentity)
                return
              }
              if (!mode) {
                // Inherit browser identity, but keep this group's cache AND
                // language overrides. Neither is mode-dependent at replay —
                // the engine derives Accept-Language from `language` whether
                // or not a mode is set — so only the identity fields reset.
                resetPaths(
                  'browser_emulation.mode',
                  'browser_emulation.browser_type',
                  'browser_emulation.browser_version',
                  'browser_emulation.platform',
                  'browser_emulation.custom_user_agent',
                )
                return
              }
              // The identity fields the new mode forbids are written as
              // explicit empties, not reset: a reset would inherit the
              // script's browser (or User-Agent) into a mode the DSL
              // rejects it in, with the control disabled to clear it.
              if (mode === 'custom') {
                // An earlier Specific (or Engine default) left the User-Agent
                // overridden to empty; over an inherited custom User-Agent that
                // empty would fail validation, so it inherits again.
                const inheritUserAgent = customUserAgentOverridden && !draft.browser_emulation?.custom_user_agent && Boolean(inheritedCustomUserAgent)
                patchBrowserEmulation({
                  mode: 'custom',
                  browser_type: '',
                  browser_version: '',
                  platform: '',
                  ...(inheritUserAgent ? { custom_user_agent: undefined } : {}),
                })
              } else {
                patchBrowserEmulation({ mode: 'specific', custom_user_agent: '' })
              }
            }}
          >
            <option value="">{inheritLabel(inheritedBrowserEmulation.mode, BROWSER_EMULATION_MODE_OPTIONS)}</option>
            {modeOverriddenEmpty && <option value={ENGINE_DEFAULT_MODE_OPTION}>None (engine default)</option>}
            {BROWSER_EMULATION_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>
        ))}
        {field('browser_emulation.browser_type', catalogLabel('browser_emulation.browser_type'), (
        <label>
          <span>Browser</span>
          <select
            className="settings-input"
            value={effectiveBrowserEmulation.browser_type || ''}
            disabled={effectiveBrowserEmulation.mode === 'custom'}
            aria-label={catalogLabel('browser_emulation.browser_type')}
            onChange={event => patchBrowserEmulation(event.target.value
              // A new browser starts from its own latest version and default
              // platform: the previous browser's may not exist for it.
              ? { mode: 'specific', browser_type: event.target.value, browser_version: '', platform: '' }
              // Engine default overrides the browser identity to empty, so the
              // script's browser no longer applies; Mode > Inherit inherits it
              // (the Mode select then shows None (engine default), not Inherit).
              : engineDefaultIdentity)}
          >
            <option value="">Engine default</option>
            {browserEmulationCatalog.browsers.map(browser => (
              <option key={browser.type} value={browser.type}>{browser.label}</option>
            ))}
          </select>
        </label>
        ))}
        {field('browser_emulation.browser_version', catalogLabel('browser_emulation.browser_version'), (
        <label>
          <span>Version</span>
          <select
            className="settings-input"
            value={effectiveBrowserEmulation.browser_version || ''}
            disabled={effectiveBrowserEmulation.mode === 'custom' || !effectiveBrowserEmulation.browser_type}
            aria-label={catalogLabel('browser_emulation.browser_version')}
            onChange={event => patchBrowserIdentityLeaf('browser_version', event.target.value)}
          >
            <option value="">Latest</option>
            {unavailableEmulationVersion && (
              <option value={unavailableEmulationVersion}>{unavailableEmulationVersion} (not available for {selectedEmulationBrowser?.label})</option>
            )}
            {(selectedEmulationBrowser?.versions || []).map(version => (
              <option key={version} value={version}>{version}</option>
            ))}
          </select>
        </label>
        ))}
        {field('browser_emulation.platform', catalogLabel('browser_emulation.platform'), (
        <label>
          <span>Platform</span>
          <select
            className="settings-input"
            value={effectiveBrowserEmulation.platform || ''}
            disabled={effectiveBrowserEmulation.mode === 'custom' || !effectiveBrowserEmulation.browser_type}
            aria-label={catalogLabel('browser_emulation.platform')}
            onChange={event => patchBrowserIdentityLeaf('platform', event.target.value)}
          >
            <option value="">Browser default</option>
            {unavailableEmulationPlatform && (
              <option value={unavailableEmulationPlatform}>
                {browserEmulationCatalog.platforms.find(candidate => candidate.id === unavailableEmulationPlatform)?.label || unavailableEmulationPlatform}
                {' '}(not available for {selectedEmulationBrowser?.label})
              </option>
            )}
            {(selectedEmulationBrowser?.platforms || []).map(platform => (
              <option key={platform} value={platform}>
                {browserEmulationCatalog.platforms.find(candidate => candidate.id === platform)?.label || platform}
              </option>
            ))}
          </select>
        </label>
        ))}
        {field('browser_emulation.language', catalogLabel('browser_emulation.language'), (
        <label>
          <span>Language</span>
          <select
            className="settings-input"
            value={effectiveBrowserEmulation.language || ''}
            aria-label={catalogLabel('browser_emulation.language')}
            onChange={event => patchBrowserEmulation({ language: event.target.value || emptyBrowserEmulationChoice('language') })}
          >
            <option value="">Engine default</option>
            {browserEmulationCatalog.languages.map(language => (
              <option key={language.tag} value={language.tag}>{language.label}</option>
            ))}
          </select>
        </label>
        ))}
        {field('browser_emulation.custom_user_agent', catalogLabel('browser_emulation.custom_user_agent'), (
        <label className="scenario-browser-grid-wide">
          <span>{catalogLabel('browser_emulation.custom_user_agent')}</span>
          <input
            className="settings-input"
            value={effectiveBrowserEmulation.custom_user_agent || ''}
            disabled={effectiveBrowserEmulation.mode !== 'custom'}
            placeholder={customUserAgentOverridden ? undefined : inh(inheritedBrowserEmulation.custom_user_agent)}
            aria-label={catalogLabel('browser_emulation.custom_user_agent')}
            onChange={event => {
              // Clearing the field inherits a lower layer's custom User-Agent
              // again rather than overriding it to an empty one custom mode rejects.
              if (!event.target.value && inheritedCustomUserAgent) {
                resetPaths('browser_emulation.custom_user_agent')
                return
              }
              patchBrowserIdentityLeaf('custom_user_agent', event.target.value)
            }}
          />
        </label>
        ), true)}
      </div>
      <div className="http-cache-canonical-note" role="note">
        Cache enablement and per-iteration cleanup are configured in HTTP transport → Session &amp; cache.
        <button type="button" className="link-button runtime-override-action-link" onClick={onOpenSessionCache}>Open Session &amp; cache</button>
      </div>
      {soapOnly && <div className="sub-header"><SoapInactiveBadge block="browser_emulation_cache" /></div>}
      <div className="scenario-browser-grid" aria-label="Browser cache simulation">
        {BROWSER_CACHE_SWITCHES.map(option => {
          const path = `browser_emulation.cache.${option.key}`
          const lower = (emulation: BrowserEmulationSettings) => Boolean(emulation.cache?.[option.key] ?? runtimeFieldEffectiveDefault(path))
          return field(path, option.label, (
            <TriStateOverrideSelect
              label={option.label}
              value={boolOverride(path)}
              inheritedValue={triInherited(path, lower(inheritedBrowserEmulation), lower(effectiveBrowserEmulation))}
              // The two storage options need the HTTP response cache (Session & cache).
              disabled={option.needsCache && !httpSettingsValue.cache_enabled}
              onChange={next => (next === undefined ? resetPaths(path) : patchBrowserEmulation({ cache: { [option.key]: next } }))}
            />
          ))
        })}
      </div>
      <div className="scenario-browser-grid">
        {field('browser_emulation.cache.clear_cache_for_new_user', catalogLabel('browser_emulation.cache.clear_cache_for_new_user'), (
          <TriStateOverrideSelect
            label={catalogLabel('browser_emulation.cache.clear_cache_for_new_user')}
            value={boolOverride('browser_emulation.cache.clear_cache_for_new_user')}
            // Unset clears the cache for a new user (dsl BrowserCacheSimulationConfig).
            inheritedValue={triInherited('browser_emulation.cache.clear_cache_for_new_user', inheritedBrowserEmulation.cache?.clear_cache_for_new_user ?? true, effectiveBrowserEmulation.cache?.clear_cache_for_new_user ?? true)}
            onChange={next => patchBrowserEmulation({ cache: { clear_cache_for_new_user: next } })}
          />
        ))}
      </div>
      {children}
    </>
  )
}
