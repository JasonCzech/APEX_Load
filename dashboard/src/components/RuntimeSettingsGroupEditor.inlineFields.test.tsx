// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import RuntimeSettingsGroupEditor, { type RuntimeEditorGroup } from './RuntimeSettingsGroupEditor'
import { findInRuntimeGroups, openRuntimePanel, openRuntimeView } from './runtimeTabs/groupEditorTestNavigation'
import { CANONICAL_RUNTIME_GROUP_IDS } from './runtime-settings/canonicalRuntimeTaxonomy'
import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { type ScriptConfig } from '../types/scripts'
import { runtimeDraftFromOverride } from './runtimeSettingsModel'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'

// Every control of the group override editor carries its provenance badge and
// an in-place Reset to inherited; on/off settings read Inherit / Enabled /
// Disabled, and an erased field inherits again instead of pinning a value.

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root
let latest: ScenarioRuntimeSettingsDraft | undefined

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  latest = undefined
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

interface HarnessProps {
  group: RuntimeEditorGroup
  initial?: ScenarioRuntimeSettingsDraft
  scenarioDefault?: RuntimeSettingsOverride
}

function Harness({ group, initial, scenarioDefault }: HarnessProps) {
  const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>(initial)
  return (
    <RuntimeSettingsGroupEditor
      groups={[group]}
      focusedIndex={0}
      onFocusChange={() => {}}
      scenarioDefault={scenarioDefault}
      overrides={[draft]}
      onChange={(_, next) => {
        latest = next
        setDraft(next)
      }}
      onApplyToGroups={() => {}}
    />
  )
}

function mount(props: HarnessProps) {
  act(() => root.render(<Harness {...props} />))
}

function payload() {
  return latest ? buildRuntimeSettingsPayload(latest) : undefined
}

function fieldFor(path: string): HTMLElement {
  const found = findInRuntimeGroups(container, () => container.querySelector<HTMLElement>(`.runtime-override-field[data-override-path="${path}"]`))
  if (!found) throw new Error(`override field not found: ${path}`)
  return found
}

function badgeText(path: string): string {
  return (fieldFor(path).querySelector('.runtime-field-provenance')?.textContent || '').trim()
}

function resetButton(path: string): HTMLButtonElement | null {
  return fieldFor(path).querySelector('.runtime-override-reset')
}

function setSelect(select: HTMLSelectElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!.call(select, value)
    select.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

function setInput(input: HTMLInputElement | HTMLTextAreaElement, value: string) {
  const prototype = input instanceof HTMLTextAreaElement ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype
  act(() => {
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function click(element: Element) {
  act(() => element.dispatchEvent(new MouseEvent('click', { bubbles: true })))
}

function listed(): string[] {
  return payload()?.override_fields ?? []
}

/** A script config that sets `path` (config.<path>) to `value`. */
function configWith(path: string, value: unknown): ScriptConfig {
  const config: Record<string, unknown> = { base_url: '' }
  const keys = path.split('.')
  let node = config
  keys.slice(0, -1).forEach(key => {
    node[key] = node[key] ?? {}
    node = node[key] as Record<string, unknown>
  })
  node[keys[keys.length - 1]] = value
  return config as unknown as ScriptConfig
}

describe('RuntimeSettingsGroupEditor on/off settings', () => {
  it.each([
    ['error_handling.snapshot_on_error', 'http'],
    ['log.on_error_only', 'http'],
    ['log.redact_run_evidence', 'http'],
    ['think_time.ignore', 'http'],
    ['web_runtime.data_formatting.auto_detect', 'http'],
    ['browser_emulation.cache.download_non_html_resources', 'http'],
    ['browser_emulation.cache.new_user_each_iteration', 'http'],
    ['browser.review_policy.allow_review_required', 'browser'],
    ['browser.capture_interactions', 'browser'],
    ['java_vuser.use_xbootclasspath', 'java_vuser'],
    ['java_vuser.skip_parameter_evaluation', 'java_vuser'],
  ])('%s reads Inherit, Enabled or Disabled with its badge and reset in place', (path, protocol) => {
    mount({ group: { name: 'G', scriptId: 's1', protocol, scriptConfig: configWith(path, true) } })
    const select = () => fieldFor(path).querySelector('select') as HTMLSelectElement
    // The script enables it and the group inherits that.
    expect(select().value).toBe('')
    expect(select().options[0].textContent).toBe('Inherit (Enabled)')
    expect(badgeText(path)).toBe('Script default')
    expect(resetButton(path)).toBeNull()

    // Disabled is this layer's own explicit false.
    setSelect(select(), 'false')
    expect(listed()).toContain(path)
    expect(select().value).toBe('false')
    expect(badgeText(path)).toBe('Group override')

    // The in-place reset (or Inherit) returns it to the script's value.
    click(resetButton(path)!)
    expect(listed()).not.toContain(path)
    expect(select().value).toBe('')
    setSelect(select(), 'true')
    expect(listed()).toContain(path)
    setSelect(select(), '')
    expect(listed()).not.toContain(path)
  })

  it('reads a saved Disabled back as Disabled after the server drops the false', () => {
    // Plain Go bools omit false; the listed path keeps the explicit Disabled.
    mount({
      group: { name: 'G', scriptId: 's1', protocol: 'http', scriptConfig: configWith('error_handling.snapshot_on_error', true) },
      initial: runtimeDraftFromOverride({ error_handling: {}, think_time: {}, override_fields: ['error_handling.snapshot_on_error', 'think_time.ignore'] } as unknown as RuntimeSettingsOverride),
    })
    for (const path of ['error_handling.snapshot_on_error', 'think_time.ignore']) {
      expect((fieldFor(path).querySelector('select') as HTMLSelectElement).value).toBe('false')
      expect(badgeText(path)).toBe('Group override')
    }
  })

  it('reads the extended log options as one field with its badge and reset', () => {
    mount({ group: { name: 'G', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: '' } } })
    const option = (label: string) => Array.from(fieldFor('log.extended_options').querySelectorAll('label'))
      .find(candidate => candidate.textContent?.includes(label))!.querySelector('input') as HTMLInputElement
    click(option('Data returned'))
    expect(payload()?.log?.extended_options).toEqual(['data_returned'])
    expect(badgeText('log.extended_options')).toBe('Group override')
    click(resetButton('log.extended_options')!)
    expect(listed()).not.toContain('log.extended_options')
  })
})

describe('RuntimeSettingsGroupEditor erase and whole numbers', () => {
  it('shows the error history buffer as this layer\'s value, inheriting again when erased', () => {
    mount({ group: { name: 'G', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: '' } }, scenarioDefault: { log: { error_buffer_bytes: 204800 } } })
    const input = () => fieldFor('log.error_buffer_bytes').querySelector('input') as HTMLInputElement
    expect(input().value).toBe('')
    expect(input().placeholder).toBe('Inherit (204800)')
    expect(badgeText('log.error_buffer_bytes')).toBe('Scenario default')
    setInput(input(), '300000.5')
    expect(payload()?.log?.error_buffer_bytes).toBe(300000)
    expect(listed()).toContain('log.error_buffer_bytes')
    setInput(input(), '')
    expect(listed()).not.toContain('log.error_buffer_bytes')
    expect(input().value).toBe('')
  })

  it('drops the decimals of whole-number retries and iterations', () => {
    mount({ group: { name: 'G', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: '' } } })
    setInput(fieldFor('error_handling.max_retries').querySelector('input')!, '2.5')
    expect(payload()?.error_handling?.max_retries).toBe(2)
    setInput(fieldFor('run_logic.iterations').querySelector('input')!, '3.9')
    expect(payload()?.run_logic?.iterations).toBe(3)
  })

  it('returns an erased think time percentage to inherited instead of writing 0', () => {
    mount({ group: { name: 'G', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: '', think_time: { type: 'random_percentage', min_percent: 50, max_percent: 150 } } } })
    const input = () => fieldFor('think_time.min_percent').querySelector('input') as HTMLInputElement
    expect(input().value).toBe('')
    expect(input().placeholder).toBe('Inherit (50)')
    setInput(input(), '80')
    expect(payload()?.think_time?.min_percent).toBe(80)
    expect(badgeText('think_time.min_percent')).toBe('Group override')
    setInput(input(), '')
    expect(listed()).not.toContain('think_time.min_percent')
  })

  it('inherits a MIME exclusion list again when its entries are erased, and clears it only on request', () => {
    mount({ group: { name: 'G', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: '', http: { cache_excluded_mime_types: ['image/png'] } } } })
    const path = 'http.cache_excluded_mime_types'
    const textarea = () => fieldFor(path).querySelector('textarea') as HTMLTextAreaElement
    expect(textarea().placeholder).toBe('image/png')
    setInput(textarea(), 'text/css')
    expect(payload()?.http?.cache_excluded_mime_types).toEqual(['text/css'])
    setInput(textarea(), '')
    expect(listed()).not.toContain(path)
    expect(textarea().placeholder).toBe('image/png')
    // Running with no exclusions is its own action, shown as an override.
    click(Array.from(fieldFor(path).querySelectorAll('button')).find(button => button.textContent === 'Override with no value')!)
    expect(listed()).toContain(path)
    expect(badgeText(path)).toBe('Group override')
    expect(textarea().placeholder).toBe('No MIME types (overrides inherited)')
  })
})

describe('RuntimeSettingsGroupEditor sub-editor provenance', () => {
  it('gives replay-policy, QUIC and Web/HTTP fields their badge and reset in place, not a panel-list row', () => {
    mount({
      group: { name: 'G', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: '' } },
      initial: runtimeDraftFromOverride({
        http: { ip_version: 'ipv6', quic: { handshake_timeout_ms: 5000 } },
        web_runtime: { network_simulation: { latency_ms: 50 } },
        override_fields: ['http.ip_version', 'http.quic.handshake_timeout_ms', 'web_runtime.network_simulation.latency_ms'],
      } as RuntimeSettingsOverride),
    })
    for (const path of ['http.ip_version', 'http.quic.handshake_timeout_ms', 'web_runtime.network_simulation.latency_ms']) {
      expect(badgeText(path)).toBe('Group override')
      expect(resetButton(path)).toBeTruthy()
      expect(container.querySelector(`[data-testid="runtime-override-panel-list"] li[data-override-path="${path}"]`)).toBeNull()
    }
    click(resetButton('web_runtime.network_simulation.latency_ms')!)
    expect(listed()).toEqual(['http.ip_version', 'http.quic.handshake_timeout_ms'])
  })

  it('shows request defaults as this layer\'s own values and names each part\'s own source', () => {
    mount({
      group: {
        name: 'G',
        scriptId: 's1',
        protocol: 'http',
        scriptConfig: { base_url: '', http: { user_agent: 'ScriptAgent/1', default_header_list: [{ name: 'X-Script', value: '1' }] } },
      },
      // The group overrides only a timeout.
      initial: runtimeDraftFromOverride({ http: { connect_timeout_ms: 2000 }, override_fields: ['http.connect_timeout_ms'] } as RuntimeSettingsOverride),
    })
    openRuntimePanel(container, 'Request Defaults')
    const userAgent = fieldFor('http.user_agent').querySelector('input') as HTMLInputElement
    expect(userAgent.value).toBe('')
    expect(userAgent.placeholder).toBe('Inherit (ScriptAgent/1)')
    expect(badgeText('http.user_agent')).toBe('Script default')
    expect(badgeText('http.default_header_list')).toBe('Script default')
    const panel = container.querySelector('[data-http-subtab-panel="request_defaults"]')!
    expect(panel.querySelector('.http-settings-summary .http-setting-origin')?.textContent).toBe('Script default')
    click(Array.from(panel.querySelectorAll('button')).find(button => button.textContent === 'Show preview')!)
    const preview = Array.from(panel.querySelectorAll('[aria-label="Effective request headers"] [role="listitem"]'))
      .find(item => item.querySelector('code')?.textContent === 'X-Script')
    expect(preview?.querySelector('.http-preview-origin')?.textContent).toBe('Script default')
    // The whole HTTP section is partly this group's.
    expect(container.querySelector('.http-settings-persistent-summary .http-setting-origin')?.textContent).toBe('Partly overridden')

    // Erasing a typed User-Agent inherits the script's again.
    setInput(userAgent, 'GroupAgent/2')
    expect(payload()?.http?.user_agent).toBe('GroupAgent/2')
    expect(badgeText('http.user_agent')).toBe('Group override')
    setInput(fieldFor('http.user_agent').querySelector('input') as HTMLInputElement, '')
    expect(listed()).not.toContain('http.user_agent')
  })

  it('keeps a v1 whole HTTP section labelled as this group\'s', () => {
    mount({
      group: { name: 'G', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: '', http: { user_agent: 'ScriptAgent/1' } } },
      initial: runtimeDraftFromOverride({ http: { connect_timeout_ms: 2000 } }),
    })
    openRuntimePanel(container, 'Request Defaults')
    expect(container.querySelector('.http-settings-persistent-summary .http-setting-origin')?.textContent).toBe('Group override')
  })
})

describe('RuntimeSettingsGroupEditor controls sweep', () => {
  it.each(['http', 'browser', 'java_vuser', 'soap', 'websocket', 'kafka', 'grpc', 'database'])('renders every %s control inside a field with its badge and reset', protocol => {
    mount({ group: { name: 'G', scriptId: 's1', protocol, scriptConfig: { base_url: '' } } })
    const stray = new Set<string>()
    for (const groupId of CANONICAL_RUNTIME_GROUP_IDS) {
      if (!container.querySelector(`[data-testid="runtime-settings-canonical-group-${groupId}"]`)) continue
      openRuntimeView(container, groupId)
      for (const control of Array.from(container.querySelectorAll<HTMLElement>('input, select, textarea'))) {
        // The rail's group search is navigation, not a setting.
        if (control.closest('.runtime-override-field') || control.getAttribute('aria-label') === 'Search runtime settings groups') continue
        stray.add(`${groupId}: ${(control.closest('label')?.querySelector('span')?.textContent || control.getAttribute('aria-label') || '').trim()}`)
      }
    }
    expect([...stray]).toEqual([])
  })
})
