// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import DebugSessionOverridesPanel from './DebugSessionOverridesPanel'
import { isSessionOverridden, sessionOverrideValue, setSessionOverride, type DebugSessionOverrideDraft } from './debugSessionOverrides'
import { partialRuntimeOverrideFromDraft } from './runtimeSettingsModel'
import { DEBUG_OVERRIDE_FIELDS, debugOverrideSearchFields } from './debugSessionOverrideFields'
import { effectiveRuntimeFieldLabel, hasCuratedRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
import { canonicalGroupDescription } from './runtime-settings/canonicalRuntimeGroupSearch'
import { getCanonicalRuntimeGroup } from './runtime-settings/canonicalRuntimeTaxonomy'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const SCRIPT: ScriptDefinition = {
  name: 'Checkout',
  version: '1.0',
  protocol: 'http',
  config: { base_url: 'https://shop.example.test', http: { proxy: { url: 'http://proxy.test', password: 'script-proxy-secret' } } },
  actions: [{ name: 'Home', type: 'request', method: 'GET', target: '/' }],
}

let container: HTMLDivElement
let root: Root
let latest: DebugSessionOverrideDraft | undefined
const onPromote = vi.fn(() => 2)

function Harness({ script = SCRIPT, storedUnmodified = true, ignoreThinkTime = false, disabled = false }: { script?: ScriptDefinition; storedUnmodified?: boolean; ignoreThinkTime?: boolean; disabled?: boolean }) {
  const [overrides, setOverrides] = useState<DebugSessionOverrideDraft | undefined>()
  latest = overrides
  return (
    <DebugSessionOverridesPanel
      script={script}
      overrides={overrides}
      onChange={next => setOverrides(next)}
      disabled={disabled}
      storedUnmodified={storedUnmodified}
      ignoreThinkTime={ignoreThinkTime}
      engineDefaults={{ base_url: '', http: { request_timeout_ms: 60000, connect_timeout_ms: 30000, keep_alive: true } }}
      onPromote={onPromote}
    />
  )
}

async function render(element: React.ReactElement) {
  await act(async () => { root.render(element) })
}

async function selectGroup(id: string) {
  const pill = container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${id}"]`)
  expect(pill).toBeTruthy()
  await act(async () => { pill!.click() })
}

async function typeInto(element: HTMLInputElement | HTMLSelectElement, value: string) {
  const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  await act(async () => {
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

function field(path: string): HTMLElement | null {
  return container.querySelector<HTMLElement>(`[data-override-path="${path}"]`)
}

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  latest = undefined
  onPromote.mockClear()
})

afterEach(async () => {
  await act(async () => { root.unmount() })
  container.remove()
})

describe('DebugSessionOverridesPanel', () => {
  it('mounts the shared runtime settings editor in debug mode', async () => {
    await render(<Harness />)
    const editor = container.querySelector('[data-testid="runtime-settings-editor"]')
    expect(editor?.getAttribute('data-runtime-editor-mode')).toBe('debug')
    expect(container.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Debug session overrides')
  })

  it('says how a saved script and an edited draft combine with the overrides', async () => {
    await render(<Harness />)
    expect(container.querySelector('[data-testid="debug-session-overrides-source"]')?.textContent).toContain('The script itself is not sent')
    await render(<Harness storedUnmodified={false} />)
    expect(container.querySelector('[data-testid="debug-session-overrides-source"]')?.textContent).toContain('The run sends the editor’s copy of the script (it has unsaved edits, or its saved revision is not loaded), and these overrides apply on top of it')
  })

  it('does not tell a browser script that native browser replay skips the session overrides', async () => {
    await render(<Harness script={{ ...SCRIPT, protocol: 'browser' }} />)
    expect(container.querySelector('[data-testid="debug-session-overrides-native-replay"]')).toBeNull()
    expect(container.textContent).not.toContain('apply to debug runs only')
  })

  it('starts timeout and max connection overrides at 1 and never turns a typed 0 into 1 ms', async () => {
    await render(<Harness />)
    await selectGroup('transport_connections')
    for (const path of ['http.request_timeout_ms', 'http.connect_timeout_ms', 'http.tls_timeout_ms', 'http.idle_timeout_ms', 'http.max_conns_per_host']) {
      const input = field(path)?.querySelector<HTMLInputElement>('input')
      expect(input?.min).toBe('1')
      await typeInto(input!, '0')
      expect(container.querySelector('[role="status"]')?.textContent).toContain('must be from 1 to')
    }
    for (const path of ['http.request_timeout_ms', 'http.connect_timeout_ms', 'http.tls_timeout_ms', 'http.idle_timeout_ms', 'http.max_conns_per_host']) {
      expect(sessionOverrideValue(latest, path)).toBeUndefined()
    }
  })

  it('turns a pinned HTTP version or auth scheme off for the session with an explicit empty choice', async () => {
    await render(<Harness script={{ ...SCRIPT, config: { ...SCRIPT.config, http: { ...SCRIPT.config.http, version: '2', auth: { type: 'basic' } } } }} />)
    await selectGroup('transport_connections')
    const version = field('http.version')!.querySelector('select')!
    const auto = Array.from(version.options).find(option => option.textContent === 'Auto-negotiate (HTTP/2 or HTTP/1.1)')!
    await typeInto(version, auto.value)
    expect(latest?.override_fields).toEqual(['http.version'])
    expect(sessionOverrideValue(latest, 'http.version') ?? '').toBe('')
    expect(field('http.version')!.querySelector('select')!.selectedOptions[0].textContent).toBe('Auto-negotiate (HTTP/2 or HTTP/1.1)')
    await selectGroup('security_proxy_auth')
    const auth = field('http.auth.type')!.querySelector('select')!
    await typeInto(auth, Array.from(auth.options).find(option => option.textContent === 'None')!.value)
    expect(latest?.override_fields).toEqual(['http.version', 'http.auth.type'])
    expect(field('http.auth.type')!.querySelector('select')!.selectedOptions[0].textContent).toBe('None')
  })

  it('starts the SOAP timestamp TTL override at 1, since 0 means the 300 s default and not "no timestamp"', async () => {
    await render(<Harness script={{ ...SCRIPT, protocol: 'soap', config: { ...SCRIPT.config, soap: { version: '1.1' } } }} />)
    await selectGroup('security_proxy_auth')
    const input = field('soap.ws_security.timestamp.ttl_seconds')?.querySelector<HTMLInputElement>('input')
    expect(input?.min).toBe('1')
    // A typed 0 is refused (never stored as another value) and says why.
    await typeInto(input!, '0')
    expect(container.querySelector('[role="status"]')?.textContent).toContain('must be at least 1')
    expect(sessionOverrideValue(latest, 'soap.ws_security.timestamp.ttl_seconds')).toBeUndefined()
    await typeInto(input!, '60')
    expect(sessionOverrideValue(latest, 'soap.ws_security.timestamp.ttl_seconds')).toBe(60)
  })

  it('turns the script WS-Security timestamp off for the session, then back on with the script TTL kept', async () => {
    await render(<Harness script={{ ...SCRIPT, protocol: 'soap', config: { ...SCRIPT.config, soap: { version: '1.1', ws_security: { timestamp: { ttl_seconds: 60 } } } } }} />)
    await selectGroup('security_proxy_auth')
    const send = () => field('soap.ws_security.timestamp')!.querySelector<HTMLSelectElement>('select')!
    expect(send().options[0].textContent).toBe('Inherit (Sent)')
    await typeInto(send(), 'false')
    expect(isSessionOverridden(latest, 'soap.ws_security.timestamp')).toBe(true)
    expect(sessionOverrideValue(latest, 'soap.ws_security.timestamp')).toBeUndefined()
    const row = partialRuntimeOverrideFromDraft(latest)
    expect(row?.override_fields).toEqual(['soap.ws_security.timestamp'])
    expect(row?.soap?.ws_security?.timestamp).toBeUndefined()
    expect(send().value).toBe('false')
    await typeInto(send(), 'true')
    expect(sessionOverrideValue(latest, 'soap.ws_security.timestamp')).toEqual({})
    await typeInto(send(), '')
    expect(latest).toBeUndefined()
  })

  it('overrides one timeout as a partial row with session provenance, then resets it', async () => {
    await render(<Harness />)
    await selectGroup('transport_connections')
    const input = field('http.request_timeout_ms')?.querySelector<HTMLInputElement>('input')
    expect(input).toBeTruthy()
    expect(input!.placeholder).toBe('Inherit (60000)')
    expect(field('http.request_timeout_ms')?.getAttribute('data-provenance')).toBe('engine_default')
    await typeInto(input!, '5000')
    expect(latest?.override_fields).toEqual(['http.request_timeout_ms'])
    expect(field('http.request_timeout_ms')?.getAttribute('data-provenance')).toBe('session_override')
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-transport_connections"]')?.textContent).toBe('1 override')
    const reset = field('http.request_timeout_ms')?.querySelector<HTMLButtonElement>('.runtime-override-reset')
    expect(reset).toBeTruthy()
    await act(async () => { reset!.click() })
    expect(latest).toBeUndefined()
  })

  it('offers a three-state keep-alive whose Inherit names the effective value', async () => {
    await render(<Harness />)
    await selectGroup('transport_connections')
    const select = field('http.keep_alive')?.querySelector<HTMLSelectElement>('select')
    expect(select).toBeTruthy()
    expect(select!.options[0].textContent).toBe('Inherit (Enabled)')
    await typeInto(select!, 'false')
    expect(latest?.http?.keep_alive).toBe(false)
    expect(latest?.override_fields).toEqual(['http.keep_alive'])
  })

  it('never shows the script proxy password and sends a typed one as an override', async () => {
    await render(<Harness />)
    await selectGroup('security_proxy_auth')
    const password = field('http.proxy.password')?.querySelector<HTMLInputElement>('input[type="password"]')
    expect(password).toBeTruthy()
    expect(password!.value).toBe('')
    expect(password!.placeholder).toBe('Inherit (set by the script)')
    expect(container.innerHTML).not.toContain('script-proxy-secret')
    await typeInto(password!, 'session-secret')
    expect(latest?.http?.proxy?.password).toBe('session-secret')
    expect(latest?.override_fields).toEqual(['http.proxy.password'])
  })

  it('never shows the script HTTP auth password and sends a typed one as an override', async () => {
    const script: ScriptDefinition = {
      ...SCRIPT,
      config: { ...SCRIPT.config, http: { auth: { type: 'basic', username: 'script-user', password: 'script-auth-secret' } } },
    }
    await render(<Harness script={script} />)
    await selectGroup('security_proxy_auth')
    for (const path of ['http.tls.max_version', 'http.tls.insecure_skip_verify', 'http.auth.type', 'http.auth.username', 'http.auth.token', 'http.auth.domain']) {
      expect(field(path), path).toBeTruthy()
    }
    const password = field('http.auth.password')?.querySelector<HTMLInputElement>('input[type="password"]')
    expect(password).toBeTruthy()
    expect(password!.value).toBe('')
    expect(container.innerHTML).not.toContain('script-auth-secret')
    await typeInto(password!, 'session-auth-secret')
    expect(latest?.http?.auth?.password).toBe('session-auth-secret')
    expect(latest?.override_fields).toEqual(['http.auth.password'])
  })

  it('leaves the Debug-option-owned settings to Debug options', async () => {
    await render(<Harness />)
    await selectGroup('errors_logging_diagnostics')
    expect(field('error_handling.max_retries')).toBeTruthy()
    expect(field('log.level')).toBeTruthy()
    expect(field('error_handling.continue_on_error')).toBeNull()
    expect(container.textContent).toContain('What follows a failure is a Debug option')
    await selectGroup('run_logic_pacing')
    expect(container.textContent).toContain('Skipped in single-VUser debug replay')
    expect(container.querySelector('[data-override-path^="pacing"], [data-override-path^="run_logic"]')).toBeNull()
  })

  it('warns that think-time overrides wait for Ignore think time to turn off', async () => {
    await render(<Harness ignoreThinkTime />)
    await selectGroup('think_time')
    expect(container.textContent).toContain('Ignore think time is on in Debug options')
    expect(field('think_time.ignore')).toBeNull()
    await render(<Harness ignoreThinkTime={false} />)
    expect(container.textContent).not.toContain('Ignore think time is on in Debug options')
  })

  it('offers SOAP version and WS-Security only to SOAP scripts', async () => {
    await render(<Harness script={{ ...SCRIPT, protocol: 'soap' }} />)
    await selectGroup('protocol_behavior_session')
    expect(field('soap.version')).toBeTruthy()
    expect(field('soap.fault_handling.fail_on_fault')).toBeTruthy()
    await selectGroup('security_proxy_auth')
    expect(field('soap.ws_security.username_token.password')).toBeTruthy()
    await render(<Harness />)
    await selectGroup('protocol_behavior_session')
    expect(field('soap.version')).toBeNull()
  })

  it('adds a default header override by name', async () => {
    await render(<Harness />)
    await selectGroup('protocol_behavior_session')
    const name = container.querySelector<HTMLInputElement>('input[aria-label="Header name"]')
    const value = container.querySelector<HTMLInputElement>('input[aria-label="Header value"]')
    expect(name).toBeTruthy()
    expect(value).toBeTruthy()
    await typeInto(name!, 'X-Debug')
    await typeInto(value!, 'trace')
    const add = [...container.querySelectorAll('button')].find(button => button.textContent === 'Add header')
    expect(add).toBeTruthy()
    await act(async () => { add!.click() })
    expect(latest?.override_fields).toEqual(['http.default_headers.X-Debug'])
    expect(latest?.http?.default_headers).toEqual({ 'X-Debug': 'trace' })
  })

  it('shows the script value a header override replaces, from the ordered list', async () => {
    const script: ScriptDefinition = { ...SCRIPT, config: { ...SCRIPT.config, http: { ...SCRIPT.config.http, default_header_list: [{ name: 'X-Env', value: 'prod' }] } } }
    await render(<Harness script={script} />)
    await selectGroup('protocol_behavior_session')
    await typeInto(container.querySelector<HTMLInputElement>('input[aria-label="Header name"]')!, 'x-env')
    await typeInto(container.querySelector<HTMLInputElement>('input[aria-label="Header value"]')!, 'qa')
    await act(async () => { [...container.querySelectorAll('button')].find(button => button.textContent === 'Add header')!.click() })
    expect(container.querySelector('[data-testid="debug-session-header-script-value-x-env"]')?.textContent).toBe('Replaces the script value: prod')
  })

  it('promotes only when there is something to promote, then reports it', async () => {
    await render(<Harness />)
    const promote = () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Promote session overrides to script')
    expect(promote()?.disabled).toBe(true)
    // With nothing to promote the button says why it is unavailable, beside it and to assistive tech.
    const reason = container.querySelector('[data-testid="debug-session-promote-blocked"]')
    expect(reason?.textContent).toBe('Nothing to promote yet: set a session override first.')
    expect(promote()?.getAttribute('aria-describedby')).toBe('debug-session-promote-blocked')
    expect(promote()?.title).toBe('Nothing to promote yet: set a session override first.')
    const baseURL = field('base_url')?.querySelector<HTMLInputElement>('input')
    expect(baseURL).toBeTruthy()
    await typeInto(baseURL!, 'https://staging.example.test')
    expect(promote()?.disabled).toBe(false)
    expect(container.querySelector('[data-testid="debug-session-promote-blocked"]')).toBeNull()
    await act(async () => { promote()!.click() })
    expect(onPromote).not.toHaveBeenCalled()
    const confirm = [...container.querySelectorAll('button')].find(button => button.textContent === 'Promote 1 setting')
    expect(confirm).toBeTruthy()
    await act(async () => { confirm!.click() })
    expect(onPromote).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[role="status"]')?.textContent).toContain('Promoted 2 settings')
    expect(container.querySelector('[data-testid="debug-session-promote-preview"]')).toBeNull()
  })

  it('lists every override Promote writes, by group with the script and session values, before writing', async () => {
    await render(<Harness />)
    await typeInto(field('base_url')!.querySelector<HTMLInputElement>('input')!, 'https://staging.example.test')
    await selectGroup('transport_connections')
    await typeInto(field('http.request_timeout_ms')!.querySelector<HTMLInputElement>('input')!, '5000')
    await selectGroup('security_proxy_auth')
    await typeInto(field('http.proxy.password')!.querySelector<HTMLInputElement>('input[type="password"]')!, 'session-secret')
    await act(async () => { [...container.querySelectorAll('button')].find(button => button.textContent === 'Promote session overrides to script')!.click() })
    const preview = container.querySelector('[data-testid="debug-session-promote-preview"]')
    expect(preview).toBeTruthy()
    expect(onPromote).not.toHaveBeenCalled()
    const groups = [...preview!.querySelectorAll('strong')].map(node => node.textContent)
    expect(groups).toEqual(['Target & identity', 'Transport & connections', 'Security, proxy & auth'])
    expect(container.querySelector('[data-testid="debug-session-promote-row-base_url"]')?.textContent).toBe('Base URL: https://shop.example.test → https://staging.example.test')
    expect(container.querySelector('[data-testid="debug-session-promote-row-http.request_timeout_ms"]')?.textContent).toBe('Request timeout (ms): Not set → 5000')
    expect(container.querySelector('[data-testid="debug-session-promote-row-http.proxy.password"]')?.textContent).toContain('Set (hidden)')
    expect(preview!.textContent).not.toContain('session-secret')
    expect(preview!.textContent).not.toContain('script-proxy-secret')
    expect(preview!.textContent).toContain('the next debug run sends the editor’s copy of the script')
    await act(async () => { [...preview!.querySelectorAll('button')].find(button => button.textContent === 'Cancel')!.click() })
    expect(container.querySelector('[data-testid="debug-session-promote-preview"]')).toBeNull()
    expect(onPromote).not.toHaveBeenCalled()
    expect(latest?.override_fields).toEqual(['base_url', 'http.request_timeout_ms', 'http.proxy.password'])
  })

  it('offers the parameters of the selected think-time type and bounds the multiplier', async () => {
    await render(<Harness script={{ ...SCRIPT, config: { ...SCRIPT.config, think_time: { type: 'fixed', mean_ms: 1000 } } }} />)
    await selectGroup('think_time')
    expect(field('think_time.min_percent')).toBeNull()
    expect(field('think_time.std_ms')).toBeNull()
    const type = field('think_time.type')!.querySelector('select')!
    await typeInto(type, 'random_percentage')
    await typeInto(field('think_time.min_percent')!.querySelector<HTMLInputElement>('input')!, '50')
    await typeInto(field('think_time.max_percent')!.querySelector<HTMLInputElement>('input')!, '150')
    expect(latest?.override_fields).toEqual(['think_time.type', 'think_time.min_percent', 'think_time.max_percent'])
    expect(latest?.think_time).toMatchObject({ type: 'random_percentage', min_percent: 50, max_percent: 150 })
    expect(field('think_time.std_ms')).toBeNull()
    await typeInto(type, 'gaussian')
    expect(field('think_time.std_ms')).toBeTruthy()
    // The percentages the session still sets keep their controls (and resets).
    expect(field('think_time.min_percent')).toBeTruthy()
    const multiplier = field('think_time.multiplier')!.querySelector<HTMLInputElement>('input')!
    expect(multiplier.max).toBe('100')
    // The defaults payload omits the multiplier; it runs at the catalog default 1.
    expect(multiplier.placeholder).toBe('Inherit (1)')
    await typeInto(multiplier, '150')
    expect(sessionOverrideValue(latest, 'think_time.multiplier')).toBeUndefined()
    expect(container.querySelector('[role="status"]')?.textContent).toContain('must be from 0 to 100')
  })

  it('refuses values above the limits script validation enforces and names the range', async () => {
    await render(<Harness />)
    await selectGroup('transport_connections')
    const conns = field('http.max_conns_per_host')!.querySelector<HTMLInputElement>('input')!
    expect(conns.max).toBe('256')
    await typeInto(conns, '500')
    expect(sessionOverrideValue(latest, 'http.max_conns_per_host')).toBeUndefined()
    expect(container.querySelector('[role="status"]')?.textContent).toContain('Maximum connections per host must be from 1 to 256')
    await typeInto(field('http.request_timeout_ms')!.querySelector<HTMLInputElement>('input')!, '7200000')
    expect(sessionOverrideValue(latest, 'http.request_timeout_ms')).toBeUndefined()
    expect(container.querySelector('[role="status"]')?.textContent).toContain('from 1 to 3600000')
    await typeInto(conns, '256')
    expect(sessionOverrideValue(latest, 'http.max_conns_per_host')).toBe(256)
    expect(field('http.max_redirects')!.querySelector<HTMLInputElement>('input')!.max).toBe('50')
  })

  it('offers WS-Security nonce and created once the script or session has a UsernameToken', async () => {
    await render(<Harness script={{ ...SCRIPT, protocol: 'soap' }} />)
    await selectGroup('security_proxy_auth')
    for (const path of ['soap.ws_security.username_token.nonce', 'soap.ws_security.username_token.created', 'soap.ws_security.username_token.password_type']) {
      expect(field(path)?.querySelector('select')?.disabled, path).toBe(true)
      expect(container.querySelector(`[data-testid="debug-session-field-note-${path}"]`)?.textContent).toContain('set a WS-Security username')
    }
    const soapScript: ScriptDefinition = { ...SCRIPT, protocol: 'soap', config: { ...SCRIPT.config, soap: { ws_security: { username_token: { username: 'svc', password: 'pw' } } } } }
    await render(<Harness script={soapScript} />)
    const nonce = field('soap.ws_security.username_token.nonce')!.querySelector('select')!
    expect(nonce.disabled).toBe(false)
    await typeInto(nonce, 'true')
    await typeInto(field('soap.ws_security.username_token.created')!.querySelector('select')!, 'false')
    expect(latest?.override_fields).toEqual(['soap.ws_security.username_token.nonce', 'soap.ws_security.username_token.created'])
    expect(latest?.soap?.ws_security?.username_token).toMatchObject({ nonce: true, created: false })
  })

  it('says browser emulation owns the User-Agent instead of offering an override that is never sent', async () => {
    const emulated: ScriptDefinition = { ...SCRIPT, config: { ...SCRIPT.config, browser_emulation: { mode: 'custom', custom_user_agent: 'LoadAgent/1.0' } } }
    await render(<Harness script={emulated} />)
    await selectGroup('protocol_behavior_session')
    const input = field('http.user_agent')!.querySelector<HTMLInputElement>('input')!
    expect(input.disabled).toBe(true)
    expect(input.placeholder).toBe('Inherit (LoadAgent/1.0)')
    expect(field('http.user_agent')!.getAttribute('data-provenance')).toBe('script')
    expect(container.querySelector('[data-testid="debug-session-field-note-http.user_agent"]')?.textContent).toContain('Browser emulation (custom User-Agent) sets the User-Agent')
    await render(<Harness />)
    await selectGroup('protocol_behavior_session')
    expect(field('http.user_agent')!.querySelector<HTMLInputElement>('input')!.disabled).toBe(false)
    expect(container.querySelector('[data-testid="debug-session-field-note-http.user_agent"]')).toBeNull()
  })

  it('searches only the settings the session can override', async () => {
    await render(<Harness />)
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    await typeInto(search, 'quic')
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-transport_connections"]')).toBeNull()
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-search-empty"]')).toBeTruthy()
    await typeInto(search, 'request timeout')
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-transport_connections"]')).toBeTruthy()
  })

  it('describes each group by the settings the session can override, omits the summary accordion in debug header, and searches those fields', async () => {
    await render(<Harness />)
    expect(container.querySelector('[data-testid="runtime-editor-active-group-summary"]')).toBeNull()
    await selectGroup('transport_connections')
    // The full group description lists QUIC and other settings the debugger never offers.
    const transportDesc = canonicalGroupDescription(getCanonicalRuntimeGroup('transport_connections'), debugOverrideSearchFields('http'))
    expect(transportDesc).not.toMatch(/quic/i)
    expect(transportDesc).toContain('Request timeout')
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    // Every word of the session-scoped group description finds the group.
    for (const word of transportDesc.split(/[^A-Za-z]+/).filter(item => item.length > 3)) {
      await typeInto(search, word)
      expect(container.querySelector('[data-testid="runtime-settings-canonical-group-transport_connections"]'), word).toBeTruthy()
    }
    await typeInto(search, '')
    await selectGroup('protocol_behavior_session')
    const protocolDesc = canonicalGroupDescription(getCanonicalRuntimeGroup('protocol_behavior_session'), debugOverrideSearchFields('http'))
    expect(protocolDesc).toContain('Default headers')
  })

  it('searches the default headers editor the panel renders for HTTP and nothing it hides', async () => {
    const pill = (id: string) => container.querySelector(`[data-testid="runtime-settings-canonical-group-${id}"]`)
    await render(<Harness />)
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    await typeInto(search, 'default headers')
    expect(pill('protocol_behavior_session')).toBeTruthy()
    // The script's think time type uses neither the std dev nor the percentages, so the panel hides them.
    await typeInto(search, 'std dev')
    expect(pill('think_time')).toBeNull()
    await typeInto(search, 'percent')
    expect(pill('think_time')).toBeNull()
    await render(<Harness script={{ ...SCRIPT, config: { ...SCRIPT.config, think_time: { type: 'gaussian', mean_ms: 500 } } }} />)
    await typeInto(container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!, 'std dev')
    expect(pill('think_time')).toBeTruthy()
    // A protocol without the HTTP headers editor never matches it.
    await render(<Harness script={{ ...SCRIPT, protocol: 'kafka' }} />)
    await typeInto(container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!, 'default headers')
    expect(pill('protocol_behavior_session')).toBeNull()
  })

  it('offers base URL only to protocols that read it and names the session scope in an empty group', async () => {
    await render(<Harness script={{ ...SCRIPT, protocol: 'kafka' }} />)
    expect(field('base_url')).toBeNull()
    expect(container.querySelector('[data-testid="debug-session-overrides-empty-group"]')?.textContent).toContain('Session overrides cover the base URL, HTTP, SOAP, think time, error handling and logging settings.')
    await render(<Harness script={{ ...SCRIPT, protocol: 'grpc' }} />)
    expect(field('base_url')).toBeTruthy()
    // JMS scripts carry their provider variant; none reads a base URL.
    for (const protocol of ['jms-solace', 'jms-ibmmq', 'jms-servicebus']) {
      await render(<Harness script={{ ...SCRIPT, protocol }} />)
      expect([protocol, field('base_url')]).toEqual([protocol, null])
    }
    await render(<Harness script={{ ...SCRIPT, protocol: 'http/2' }} />)
    expect(field('base_url')).toBeTruthy()
  })

  it('clears every session override at once', async () => {
    await render(<Harness />)
    const baseURL = field('base_url')?.querySelector<HTMLInputElement>('input')
    expect(baseURL).toBeTruthy()
    await typeInto(baseURL!, 'https://staging.example.test')
    const clear = [...container.querySelectorAll('button')].find(button => button.textContent === 'Clear session overrides')
    expect(clear).toBeTruthy()
    await act(async () => { clear!.click() })
    expect(latest).toBeUndefined()
  })

  it('locks the fields while a run is live', async () => {
    await render(<Harness disabled />)
    expect(container.querySelector<HTMLFieldSetElement>('fieldset.debug-session-override-fields')?.disabled).toBe(true)
  })

  it('renders compact variant with Base URL, active override list, and handoff button to full Runtime settings', async () => {
    const onOpenAllOverrides = vi.fn()
    function CompactHarness({ initialOverrides }: { initialOverrides?: DebugSessionOverrideDraft }) {
      const [overrides, setOverrides] = useState<DebugSessionOverrideDraft | undefined>(initialOverrides)
      return (
        <DebugSessionOverridesPanel
          variant="compact"
          script={SCRIPT}
          overrides={overrides}
          onChange={setOverrides}
          disabled={false}
          storedUnmodified
          ignoreThinkTime={false}
          engineDefaults={{ base_url: '', http: { request_timeout_ms: 60000 } }}
          onOpenAllOverrides={onOpenAllOverrides}
        />
      )
    }
    await render(<CompactHarness initialOverrides={setSessionOverride(undefined, 'http.request_timeout_ms', 4500)} />)
    expect(container.querySelector('[data-testid="runtime-settings-canonical-groups"]')).toBeNull()
    expect(field('base_url')).toBeTruthy()
    expect(container.textContent).toContain('Request timeout (ms)')
    expect(container.textContent).toContain('4500')
    const handoffBtn = container.querySelector<HTMLButtonElement>('[data-testid="debug-open-all-session-overrides"]')!
    expect(handoffBtn.textContent).toContain('Open all runtime session overrides')
    await act(async () => { handoffBtn.click() })
    expect(onOpenAllOverrides).toHaveBeenCalledTimes(1)
  })

  it('skips disabled Clear button and focuses Open all runtime session overrides when non-HTTP compact panel has zero overrides', async () => {
    const onFocusHandled = vi.fn()
    await render(
      <DebugSessionOverridesPanel
        variant="compact"
        script={{ ...SCRIPT, protocol: 'kafka', config: { base_url: '' } }}
        overrides={undefined}
        onChange={vi.fn()}
        disabled={false}
        storedUnmodified
        ignoreThinkTime={false}
        engineDefaults={{ base_url: '' }}
        focusRequested
        onFocusHandled={onFocusHandled}
        onOpenAllOverrides={vi.fn()}
      />,
    )
    expect(document.activeElement).toBe(container.querySelector('[data-testid="debug-open-all-session-overrides"]'))
    expect(onFocusHandled).toHaveBeenCalledTimes(1)
  })
})

describe('debug session override labels', () => {
  it('names every field the way the config catalog and the shared read-only view do', () => {
    for (const spec of DEBUG_OVERRIDE_FIELDS) {
      expect(hasCuratedRuntimeFieldLabel(spec.path), spec.path).toBe(true)
      expect(spec.label, spec.path).toBe(effectiveRuntimeFieldLabel(spec.path))
    }
    const shown = (path: string) => DEBUG_OVERRIDE_FIELDS.find(field => field.path === path)?.label
    for (const spec of DEBUG_OVERRIDE_FIELDS) {
      const catalogLabel = runtimeConfigFieldDisplayLabel(spec.path)
      if (catalogLabel) expect(spec.label, spec.path).toBe(catalogLabel)
    }
    expect(shown('http.tls.min_version')).toBe('Minimum TLS version')
    expect(shown('soap.fault_handling.fail_on_fault')).toBe('Fail action on SOAP fault')
    expect(shown('http.request_timeout_ms')).toBe('Request timeout (ms)')
    expect(shown('http.max_conns_per_host')).toBe('Maximum connections per host')
    expect(shown('think_time.mean_ms')).toBe('Mean delay (ms)')
  })

  it('places provenance pills inline immediately to the right of session override controls', async () => {
    await render(<Harness />)
    const baseUrlField = field('base_url')
    expect(baseUrlField?.querySelector('.runtime-field-provenance')?.textContent).toBe('Script value')
    expect(baseUrlField?.querySelector('input')?.getAttribute('aria-label')).toBe('Base URL')

    await selectGroup('transport_connections')
    const timeoutField = field('http.request_timeout_ms')
    expect(timeoutField?.querySelector('.runtime-field-provenance')?.textContent).toBe('Engine default')
    expect(timeoutField?.querySelector('input')?.getAttribute('aria-label')).toBe('Request timeout (ms)')

    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const css = readFileSync(`${cwd}/src/components/DebugSessionOverridesPanel.css`, 'utf8') as string
    expect(css).toMatch(/\.debug-session-override-fields \.runtime-override-field\s*\{[^}]*display:\s*grid;[^}]*grid-template-columns:\s*minmax\(0,\s*1fr\)\s+auto;/)
    expect(css).toMatch(/\.debug-session-override-fields \.runtime-override-field > label,\s*\.debug-session-override-fields \.runtime-override-field > \.runtime-override-field-meta\s*\{\s*display:\s*contents;\s*\}/)
    expect(css).toMatch(/\.debug-session-override-fields \.runtime-override-field > label > :is\(input, select, textarea\)\s*\{[^}]*grid-column:\s*1;[^}]*grid-row:\s*2;/)
    expect(css).toMatch(/\.debug-session-override-fields \.runtime-override-field \.runtime-field-provenance\s*\{[^}]*grid-column:\s*2;[^}]*grid-row:\s*2;/)
  })

  it('unlocks pacing session overrides for multi-VUser runs when enabled before launch', async () => {
    await render(<Harness />)
    await selectGroup('run_logic_pacing')
    expect(field('pacing.type')).toBeNull()
    const toggle = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
      .find(box => box.closest('label')?.textContent?.includes('Configure multi-VUser pacing overrides'))!
    expect(toggle).toBeTruthy()
    await act(async () => { toggle.click() })
    const pacingModeSelect = field('pacing.type')?.querySelector<HTMLSelectElement>('select')
    expect(pacingModeSelect).toBeTruthy()
    await act(async () => {
      pacingModeSelect!.value = 'fixed_delay'
      pacingModeSelect!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const delayInput = field('pacing.delay_ms')?.querySelector<HTMLInputElement>('input')
    expect(delayInput).toBeTruthy()
    await typeInto(delayInput!, '1200')
    expect(latest?.override_fields).toEqual(['pacing.type', 'pacing.delay_ms'])
    expect(latest?.pacing).toEqual({ type: 'fixed_delay', delay_ms: 1200 })
    expect(container.textContent).toContain('Session overrides (2)')
  })
})
