import { act } from 'react'
import { CANONICAL_RUNTIME_GROUP_IDS, type CanonicalRuntimeGroupId } from '../runtime-settings/canonicalRuntimeTaxonomy'
import { PROTOCOL_OVERRIDE_TAB_LABELS, type ProtocolOverrideSpecSection } from '../runtime-settings/protocolOverrideFieldSpecs'
import { protocolOverrideSectionGroups, withoutProtocolPrefix } from './ProtocolOverrideTab'

// Test navigation for RuntimeSettingsGroupEditor, whose canonical groups (plus
// Summary) are its only navigation. Specs written against the panels a group
// holds name a group; older specs name the panel ("Think time", "TLS / SSL",
// in any letter case), which opens the group that shows it.

/** The canonical group that shows each panel of the scenario editor. */
export const PANEL_GROUP: Readonly<Record<string, CanonicalRuntimeGroupId>> = {
  'Target & identity': 'target_identity',
  'Run logic': 'run_logic_pacing',
  'Iteration pacing': 'run_logic_pacing',
  'Think time': 'think_time',
  'Error handling': 'errors_logging_diagnostics',
  'HTTP transport': 'protocol_behavior_session',
  'Request defaults': 'protocol_behavior_session',
  'Session & cache': 'protocol_behavior_session',
  'Browser (Playwright)': 'protocol_behavior_session',
  'Browser emulation': 'protocol_behavior_session',
  'Web/HTTP': 'protocol_behavior_session',
  'Java VUser': 'protocol_behavior_session',
  Connection: 'transport_connections',
  Timeouts: 'transport_connections',
  'TLS / SSL': 'security_proxy_auth',
  Proxy: 'security_proxy_auth',
  Authentication: 'security_proxy_auth',
  SOAP: 'protocol_behavior_session',
  'SOAP WS-Security': 'security_proxy_auth',
}

export function groupPill(container: ParentNode, groupId: CanonicalRuntimeGroupId): HTMLButtonElement | null {
  return container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${groupId}"]`)
}

/** Opens Summary or a canonical group. */
export function openRuntimeView(container: ParentNode, view: 'summary' | CanonicalRuntimeGroupId) {
  const button = view === 'summary'
    ? container.querySelector<HTMLButtonElement>('[data-testid="runtime-editor-summary-entry"]')
    : groupPill(container, view)
  if (!button) throw new Error(`runtime view not found: ${view}`)
  act(() => button.dispatchEvent(new MouseEvent('click', { bubbles: true })))
}

const PANEL_GROUP_BY_LOWER_CASE = new Map(Object.entries(PANEL_GROUP).map(([panel, group]) => [panel.toLowerCase(), group]))

/** The canonical group showing a panel named the way older specs name it ("Think time", "Kafka"), or a group by id. */
export function runtimePanelGroup(label: string): CanonicalRuntimeGroupId | undefined {
  // A protocol's settings span several groups; its name opens its protocol
  // behavior settings (where its maps and capabilities are), else its first group.
  const protocol = (Object.keys(PROTOCOL_OVERRIDE_TAB_LABELS) as ProtocolOverrideSpecSection[]).find(section => PROTOCOL_OVERRIDE_TAB_LABELS[section] === label)
  const protocolGroups = protocol ? protocolOverrideSectionGroups(protocol) : []
  const group = PANEL_GROUP_BY_LOWER_CASE.get(label.toLowerCase())
    ?? (protocolGroups.includes('protocol_behavior_session') ? 'protocol_behavior_session' : protocolGroups[0])
    ?? (CANONICAL_RUNTIME_GROUP_IDS.includes(label as CanonicalRuntimeGroupId) ? label as CanonicalRuntimeGroupId : undefined)
  return group
}

/** The Summary entry or group pill that opens a panel. */
export function runtimePanelButton(container: ParentNode, label: string): HTMLButtonElement {
  const group = label === 'Summary' ? 'summary' : runtimePanelGroup(label)
  if (!group) throw new Error(`no canonical group shows the panel: ${label}`)
  const button = group === 'summary'
    ? container.querySelector<HTMLButtonElement>('[data-testid="runtime-editor-summary-entry"]')
    : groupPill(container, group)
  if (!button) throw new Error(`runtime view not found: ${group}`)
  return button
}

/** Opens the group showing a panel named the way older specs name it, or a group by id. */
export function openRuntimePanel(container: ParentNode, label: string) {
  const button = runtimePanelButton(container, label)
  act(() => button.dispatchEvent(new MouseEvent('click', { bubbles: true })))
}

/**
 * Looks something up on screen, and when it is not there opens each canonical
 * group in turn until it is, as a user moves to the group a setting is in.
 */
export function findInRuntimeGroups<T>(container: ParentNode, find: () => T | null | undefined): T | null {
  const here = find()
  if (here) return here
  const start = shownRuntimeView(container)
  for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
    if (!groupPill(container, groupId)) continue
    openRuntimeView(container, groupId)
    const found = find()
    if (found) return found
  }
  // Not anywhere: leave the editor on the view it was showing.
  if (start === 'summary' || CANONICAL_RUNTIME_GROUP_IDS.includes(start as CanonicalRuntimeGroupId)) openRuntimeView(container, start as 'summary' | CanonicalRuntimeGroupId)
  return null
}

/** The canonical group the editor shows, or 'summary'. */
export function shownRuntimeView(container: ParentNode): string | null {
  return container.querySelector('[data-runtime-view]')?.getAttribute('data-runtime-view') ?? null
}

/** The panels the shown group holds, by key (target, http, kafka, soap...). */
export function shownRuntimePanels(container: ParentNode): string[] {
  return Array.from(container.querySelectorAll('[data-override-panel]')).map(panel => panel.getAttribute('data-override-panel') ?? '')
}

/** The panel names older specs use, by panel key. */
const PANEL_LABELS: Readonly<Record<string, string>> = {
  target: 'Target & identity',
  run_logic: 'Run logic',
  pacing: 'Iteration pacing',
  think_time: 'Think time',
  error_handling: 'Error handling',
  http: 'HTTP transport',
  browser_emulation: 'Browser emulation',
  web_http: 'Web/HTTP',
  soap: 'SOAP',
  java_env: 'Java VUser',
  ...PROTOCOL_OVERRIDE_TAB_LABELS,
}

/** Every panel the editor offers across its canonical groups, by the names older specs use. */
export function allRuntimePanelLabels(container: ParentNode): string[] {
  const start = shownRuntimeView(container)
  const labels: string[] = []
  for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
    if (!groupPill(container, groupId)) continue
    openRuntimeView(container, groupId)
    for (const key of shownRuntimePanels(container)) {
      const label = PANEL_LABELS[key] ?? key
      if (!labels.includes(label)) labels.push(label)
    }
  }
  if (start === 'summary' || CANONICAL_RUNTIME_GROUP_IDS.includes(start as CanonicalRuntimeGroupId)) openRuntimeView(container, start as 'summary' | CanonicalRuntimeGroupId)
  return labels
}

/**
 * A field label as specs name it, and as it reads inside its protocol's
 * sub-section, where the protocol name is not repeated ("Kafka client ID" is
 * "Client ID" under Kafka).
 */
export function runtimeLabelVariants(text: string): string[] {
  const variants = Object.values(PROTOCOL_OVERRIDE_TAB_LABELS).map(protocol => withoutProtocolPrefix(text, protocol)).filter(variant => variant && variant !== text)
  return [text, ...new Set(variants)]
}
