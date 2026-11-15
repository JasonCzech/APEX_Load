import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'
import type { CanonicalRuntimeGroupId } from '../runtime-settings/canonicalRuntimeTaxonomy'
import { PROTOCOL_OVERRIDE_FIELD_SPECS } from '../runtime-settings/protocolOverrideFieldSpecs'

// The scenario editor's Playwright browser controls (HttpTransportOverrideTab)
// and the canonical groups they sit in.

/** The Playwright option cards: on or off, with the effective value shown checked. */
export const BROWSER_OPTION_CARDS: ReadonlyArray<{ path: string; title: string; hint: string }> = [
  { path: 'browser.client_metrics', title: 'Client metrics', hint: 'Collect browser client-side metrics.' },
  { path: 'browser.capture_document_metrics', title: 'Page timings and Web Vitals', hint: "TTFB, FCP, LCP, INP and CLS per page, for Command Center and the report's Browser tab. Needs generators that support browser evidence." },
  { path: 'browser.capture_interactions', title: 'Interaction evidence', hint: "Where each click and gesture landed, never typed values, for the report's Browser tab." },
  { path: 'browser.cache_enabled', title: 'Cache enabled', hint: 'Allow the browser cache during replay.' },
  { path: 'browser.cache_content_urls', title: 'Cache content URLs', hint: 'Cache static content URLs.' },
  { path: 'browser.check_newer_versions', title: 'Check newer versions', hint: 'Check for newer resource versions.' },
  { path: 'browser.new_user_per_iteration', title: 'New user per iteration', hint: 'Start each iteration with a fresh browser profile.' },
  { path: 'browser.review_policy.allow_reviewed_javascript', title: 'Allow reviewed JavaScript', hint: 'Permit JavaScript steps that passed review.' },
  { path: 'browser.review_policy.allow_review_required', title: 'Allow review-required', hint: 'Permit steps still pending review.' },
]

/** The hand-written fields of the Browser (Playwright) sub-section's grid. */
export const SCENARIO_BROWSER_GRID_PATHS: readonly string[] = [
  'browser.device_profile',
  'browser.orientation',
  'browser.headless',
  'browser.touch_mode',
  'browser.engine',
  'browser.user_agent',
  'browser.slow_mo_ms',
  'browser.system_language',
  'browser.available_screen_width',
  'browser.available_screen_height',
  'browser.viewport.width',
  'browser.viewport.height',
  'browser.capture_screenshots',
  'browser.download_resources',
  'browser.quic',
]

/**
 * Every Playwright browser setting the scenario editor has a control for: the
 * grid fields, the option cards and the catalog-driven fields (locale, access,
 * HAR and diagnostics). The rest (SCENARIO_BROWSER_SCRIPT_ONLY) are edited on
 * the script; a group override of one is listed with its reset action, and the
 * rail search offers only these.
 */
export const SCENARIO_BROWSER_CONTROL_PATHS: readonly string[] = [
  ...SCENARIO_BROWSER_GRID_PATHS,
  ...BROWSER_OPTION_CARDS.map(card => card.path),
  ...PROTOCOL_OVERRIDE_FIELD_SPECS.browser.map(spec => spec.path),
]

/** The canonical group the catalog files a browser setting under. */
export function browserSettingGroup(path: string): CanonicalRuntimeGroupId | undefined {
  return runtimeConfigField(`config.${path}`)?.group as CanonicalRuntimeGroupId | undefined
}

/** The canonical groups whose Browser (Playwright) sub-section has a control. */
export const SCENARIO_BROWSER_CONTROL_GROUPS: ReadonlySet<CanonicalRuntimeGroupId> = new Set(
  SCENARIO_BROWSER_CONTROL_PATHS.map(browserSettingGroup).filter((group): group is CanonicalRuntimeGroupId => group !== undefined),
)
