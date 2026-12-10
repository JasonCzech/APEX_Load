// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import RuntimeSettingsGroupEditor, { type RuntimeEditorGroup } from './RuntimeSettingsGroupEditor'
import { findInRuntimeGroups, openRuntimePanel, shownRuntimePanels, shownRuntimeView } from './runtimeTabs/groupEditorTestNavigation'
import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { type ScriptConfig } from '../types/scripts'
import { applyEffectiveRuntimeSettingsToGroupsWithReport } from './runtimeSettingsApply'
import { runtimeDraftFromOverride } from './runtimeSettingsModel'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import { buildEffectiveRuntimeSummary, effectiveRuntimeFieldLabel } from './runtime-settings/effectiveRuntimeSummaryModel'
import { INHERIT_SCRIPT_VALUE } from './runtime-settings/inheritedScriptValueState'
import { ARRIVAL_BURSTINESS_HELP } from './runtime-settings/scenarioOverrideOptions'

// The scenario/group override surface: canonical 7-group rail, the override
// fields Phase 3 adds (base URL, SOAP, TLS max version, auth domain/hosts,
// retries, pacing and run logic), three-state booleans, and per-field
// provenance with Reset to inherited.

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
  scriptLayerUnknown?: boolean
  group: RuntimeEditorGroup
  initial?: ScenarioRuntimeSettingsDraft
  scenarioDefault?: RuntimeSettingsOverride
  engineDefaults?: ScriptConfig
  overrideLabel?: string
  scenarioDefaultLabel?: string
  applicableProtocols?: string[]
  scopeUsesLLMActions?: boolean
}

function Harness({ group, initial, scenarioDefault, engineDefaults, overrideLabel, scenarioDefaultLabel, applicableProtocols, scopeUsesLLMActions, scriptLayerUnknown }: HarnessProps) {
  const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>(initial)
  return (
    <RuntimeSettingsGroupEditor
      groups={[group]}
      focusedIndex={0}
      onFocusChange={() => {}}
      scenarioDefault={scenarioDefault}
      engineDefaults={engineDefaults}
      overrides={[draft]}
      overrideLabel={overrideLabel}
      scenarioDefaultLabel={scenarioDefaultLabel}
      applicableProtocols={applicableProtocols}
      scopeUsesLLMActions={scopeUsesLLMActions}
      scriptLayerUnknown={scriptLayerUnknown}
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

function clickTab(label: string) {
  openRuntimePanel(container, label)
}

function control<T extends HTMLElement>(labelText: string, selector: string): T {
  const label = findInRuntimeGroups(container, () => Array.from(container.querySelectorAll('label')).find(candidate =>
    Array.from(candidate.querySelectorAll(':scope > span')).some(span => (span.textContent || '').trim() === labelText),
  ))
  const found = label?.querySelector(selector) as T | null
  if (!found) throw new Error(`control not found for label: ${labelText}`)
  return found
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
  const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!
  act(() => {
    setter.call(select, value)
    select.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

function setInput(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
  act(() => {
    setter.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function click(element: Element) {
  act(() => element.dispatchEvent(new MouseEvent('click', { bubbles: true })))
}

function button(text: string): HTMLButtonElement {
  const found = Array.from(container.querySelectorAll('button')).find(b => (b.textContent || '').trim() === text)
  if (!found) throw new Error(`button not found: ${text}`)
  return found as HTMLButtonElement
}

const HTTP_GROUP: RuntimeEditorGroup = { name: 'Checkout', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: 'https://script.example.com' } }
const SOAP_GROUP: RuntimeEditorGroup = {
  name: 'Orders',
  scriptId: 's2',
  protocol: 'soap',
  scriptConfig: {
    base_url: 'https://soap.example.com',
    soap: {
      version: '1.1',
      namespaces: { soapenv: 'http://schemas.xmlsoap.org/soap/envelope/', ord: 'urn:orders' },
      ws_security: { username_token: { username: 'svc', password_type: 'text' } },
    },
  },
}

describe('RuntimeSettingsGroupEditor canonical rail', () => {
  it('mounts the 7-group rail in scenario mode and opens the tab holding each group', () => {
    mount({ group: HTTP_GROUP })
    expect(container.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Runtime overrides')
    const pills = Array.from(container.querySelectorAll('[data-testid^="runtime-settings-canonical-group-"][data-canonical-group]')).map(pill => pill.getAttribute('data-canonical-group'))
    expect(pills).toEqual(['target_identity', 'run_logic_pacing', 'think_time', 'transport_connections', 'security_proxy_auth', 'protocol_behavior_session', 'errors_logging_diagnostics'])

    // A pill shows its group: the HTTP TLS, proxy and authentication sub-sections for Security.
    click(container.querySelector('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]')!)
    expect(shownRuntimeView(container)).toBe('security_proxy_auth')
    expect(Array.from(container.querySelectorAll('[data-http-subtab-panel]')).map(panel => panel.getAttribute('data-http-subtab-panel'))).toEqual(['tls', 'proxy', 'authentication'])
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]')?.getAttribute('aria-pressed')).toBe('true')

    click(container.querySelector('[data-testid="runtime-settings-canonical-group-errors_logging_diagnostics"]')!)
    expect(shownRuntimePanels(container)).toEqual(['error_handling', 'transaction_sla', 'redaction_rules'])
    // The group's script steps are unknown, so its WebSocket settings are offered too.
    click(container.querySelector('[data-testid="runtime-settings-canonical-group-target_identity"]')!)
    expect(shownRuntimePanels(container)).toEqual(['target', 'env', 'websocket'])

    // Summary is the entry before the groups; while it shows, no pill is active.
    click(container.querySelector('[data-testid="runtime-editor-summary-entry"]')!)
    expect(container.querySelector('.runtime-override-summary')).toBeTruthy()
    expect(container.querySelector('.runtime-canonical-group-pill.active[data-canonical-group]')).toBeNull()
    clickTab('Think time')
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-think_time"]')?.getAttribute('aria-pressed')).toBe('true')
  })

  it('counts this layer\'s overridden paths on the group pill', () => {
    mount({ group: HTTP_GROUP, initial: runtimeDraftFromOverride({ http: { request_timeout_ms: 5000, connect_timeout_ms: 1000 }, override_fields: ['http.request_timeout_ms', 'http.connect_timeout_ms'] }) })
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-transport_connections"]')?.textContent).toBe('2 overrides')
    click(container.querySelector('[data-testid="runtime-settings-canonical-group-transport_connections"]')!)
    expect(shownRuntimeView(container)).toBe('transport_connections')
    // The pill stood for the overridden timeouts: the first one takes focus.
    expect(document.activeElement?.closest('[data-http-subtab-panel]')?.getAttribute('data-http-subtab-panel')).toBe('timeouts')
  })

  it('keeps the persistent HTTP summary out of the live regions, so field edits do not re-announce it', () => {
    mount({ group: HTTP_GROUP })
    click(container.querySelector('[data-testid="runtime-settings-canonical-group-transport_connections"]')!)
    const summary = container.querySelector('.http-settings-persistent-summary')
    expect(summary?.textContent).toContain('Effective HTTP settings')
    expect(summary?.getAttribute('role')).toBeNull()
    expect(summary?.closest('[role="status"], [aria-live]')).toBeNull()
  })
})

describe('RuntimeSettingsGroupEditor inherit placeholders', () => {
  it('says what each override input inherits, never an example that reads like an inherited value', () => {
    const allowed = /^(Inherit \(|Stored |Cleared|No value|No entries|Engine default|Required)/
    for (const protocol of ['http', 'soap', 'kafka', 'jms', 'grpc', 'database', 'websocket', 'browser']) {
      act(() => root.unmount())
      root = createRoot(container)
      mount({ group: { name: 'Group', scriptId: `g-${protocol}`, protocol, scriptConfig: { base_url: '' } } })
      for (const pill of Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid^="runtime-settings-canonical-group-"][data-canonical-group]')).map(item => item.getAttribute('data-canonical-group'))) {
        click(container.querySelector(`[data-testid="runtime-settings-canonical-group-${pill}"]`)!)
        const offending = Array.from(container.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('[data-override-path] input:not([type="checkbox"]):not([type="radio"]), [data-override-path] textarea'))
          .filter(input => !input.closest('.runtime-override-kv-row'))
          .filter(input => input.placeholder !== '' && !allowed.test(input.placeholder))
          .map(input => `${input.closest('[data-override-path]')?.getAttribute('data-override-path')}: ${input.placeholder}`)
        expect([protocol, pill, offending]).toEqual([protocol, pill, []])
      }
    }
  })

  it('moves the proxy examples into hints beside their fields', () => {
    mount({ group: HTTP_GROUP })
    click(container.querySelector('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]')!)
    expect(control<HTMLInputElement>('Proxy server URL', 'input').placeholder).toBe('Inherit (not set)')
    expect(container.querySelector('[data-field-example="http.proxy.url"]')?.textContent).toBe('For example http://proxy.example.test:8080')
    expect(container.querySelector('[data-field-example="http.proxy.no_proxy"]')?.textContent).toBe('For example localhost, 127.0.0.1')
  })
})

describe('RuntimeSettingsGroupEditor override fields', () => {
  it('overrides and resets the base URL under Target & identity', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Target & identity')
    const input = control<HTMLInputElement>('Base URL', 'input')
    expect(input.placeholder).toBe('Inherit (https://script.example.com)')
    expect(badgeText('base_url')).toBe('Script value')
    setInput(input, 'https://staging.example.com')
    expect(payload()).toEqual({ base_url: 'https://staging.example.com', override_fields: ['base_url'] })
    expect(badgeText('base_url')).toBe('Group override')
    click(resetButton('base_url')!)
    expect(latest).toBeUndefined()
  })

  it('offers the base URL only where the run applies it (the catalog protocols)', () => {
    const remount = (props: HarnessProps) => {
      act(() => root.unmount())
      root = createRoot(container)
      mount(props)
    }
    mount({ group: { name: 'Orders', scriptId: 'k1', protocol: 'kafka' } })
    clickTab('Target & identity')
    expect(container.querySelector('.runtime-override-field[data-override-path="base_url"]')).toBeNull()
    expect(container.textContent).toContain('has no base URL')
    // A stored value the run drops stays visible so it can be cleared.
    remount({ group: { name: 'Orders', scriptId: 'k1', protocol: 'kafka' }, initial: runtimeDraftFromOverride({ base_url: 'https://stale.example.com', override_fields: ['base_url'] } as RuntimeSettingsOverride) })
    clickTab('Target & identity')
    expect(fieldFor('base_url')).toBeTruthy()
    // A scope with one member that targets a base URL offers it.
    remount({ group: { name: 'Scenario defaults', scriptId: 'defaults' }, applicableProtocols: ['kafka', 'grpc'] })
    clickTab('Target & identity')
    expect(fieldFor('base_url')).toBeTruthy()
    for (const protocol of ['http', 'soap', 'java_http', 'websocket', 'grpc', 'browser', 'http/2']) {
      remount({ group: { name: 'G', scriptId: 'g', protocol } })
      clickTab('Target & identity')
      expect(fieldFor('base_url'), protocol).toBeTruthy()
    }
  })

  it('shows the SOAP tab only where a member script uses SOAP', () => {
    const panels = (groupId: string) => {
      openRuntimePanel(container, groupId)
      return shownRuntimePanels(container)
    }
    mount({ group: HTTP_GROUP })
    expect(panels('protocol_behavior_session')).not.toContain('soap')
    expect(panels('security_proxy_auth')).not.toContain('soap')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { name: 'Scenario defaults', scriptId: 'defaults' }, applicableProtocols: ['http', 'soap'] })
    // The envelope is protocol behavior; WS-Security sits with the other security settings.
    expect(panels('protocol_behavior_session')).toContain('soap')
    expect(container.querySelector('[data-soap-part="envelope"]')).toBeTruthy()
    expect(panels('security_proxy_auth')).toContain('soap')
    expect(container.querySelector('[data-soap-part="ws_security"]')).toBeTruthy()
  })

  it('says SOAP namespaces apply to generated envelopes and GET/HTML cache settings do not act on a SOAP group', () => {
    mount({ group: SOAP_GROUP })
    clickTab('SOAP')
    expect(container.querySelector('[data-testid="soap-namespaces-body-mode-badge"]')?.textContent).toContain('body_mode is generated')
    for (const testId of ['soap-inactive-cache-resource-badge', 'soap-inactive-browser-emulation-cache-badge', 'soap-inactive-web-resource-badge']) {
      expect(container.querySelector(`[data-testid="${testId}"]`)?.textContent, testId).toContain('Inactive for POST XML SOAP requests')
    }
  })

  it('shows no SOAP inactive note on an HTTP group or a mixed scope', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Session & Cache')
    expect(container.querySelector('[data-testid^="soap-inactive-"]')).toBeNull()
    mount({ group: { name: 'Scenario defaults', scriptId: 'defaults' }, applicableProtocols: ['http', 'soap'] })
    clickTab('SOAP')
    expect(container.querySelector('[data-testid^="soap-inactive-"]')).toBeNull()
  })

  it('edits SOAP version, fault handling, namespaces and WS-Security as listed paths', () => {
    mount({ group: SOAP_GROUP })
    clickTab('SOAP')
    const version = control<HTMLSelectElement>('SOAP version', 'select')
    expect(version.options[0].textContent).toBe('Inherit (SOAP 1.1)')
    setSelect(version, '1.2')
    // The envelope namespace follows the version the soapenv prefix still had the default for.
    expect(payload()).toEqual({
      soap: { version: '1.2', namespaces: { soapenv: 'http://www.w3.org/2003/05/soap-envelope', ord: 'urn:orders' } },
      override_fields: ['soap.version', 'soap.namespaces'],
    })

    const fault = control<HTMLSelectElement>('Fail action on SOAP fault', 'select')
    // An unset fail_on_fault is false.
    expect(fault.options[0].textContent).toBe('Inherit (Disabled)')
    setSelect(fault, 'true')
    expect(payload()?.soap?.fault_handling).toEqual({ fail_on_fault: true })

    setInput(container.querySelector('input[aria-label="New namespace prefix"]') as HTMLInputElement, 'xsi')
    setInput(container.querySelector('input[aria-label="New namespace URI"]') as HTMLInputElement, 'http://www.w3.org/2001/XMLSchema-instance')
    click(button('Add namespace'))
    expect(payload()?.soap?.namespaces).toEqual({
      soapenv: 'http://www.w3.org/2003/05/soap-envelope',
      ord: 'urn:orders',
      xsi: 'http://www.w3.org/2001/XMLSchema-instance',
    })

    const passwordType = control<HTMLSelectElement>('Password type', 'select')
    setSelect(passwordType, 'digest')
    setSelect(control<HTMLSelectElement>('Include nonce', 'select'), 'true')
    setSelect(control<HTMLSelectElement>('Include created timestamp', 'select'), 'false')
    setInput(control<HTMLInputElement>('Timestamp TTL (seconds)', 'input'), '300')
    expect(payload()?.soap?.ws_security).toEqual({
      username_token: { password_type: 'digest', nonce: true, created: false },
      timestamp: { ttl_seconds: 300 },
    })
    expect(payload()?.override_fields).toEqual([
      'soap.version',
      'soap.namespaces',
      'soap.fault_handling.fail_on_fault',
      'soap.ws_security.username_token.password_type',
      'soap.ws_security.username_token.nonce',
      'soap.ws_security.username_token.created',
      'soap.ws_security.timestamp.ttl_seconds',
    ])
    // The script's username keeps applying.
    expect(control<HTMLInputElement>('WS-Security username', 'input').placeholder).toBe('Inherit (svc)')
  })

  it('says when no timestamp is inherited, refuses a 0 TTL, and warns when token overrides lack a username', () => {
    const bare: RuntimeEditorGroup = { ...SOAP_GROUP, scriptConfig: { base_url: 'https://soap.example.com', soap: { version: '1.1' } } }
    mount({ group: bare })
    clickTab('SOAP')
    const ttl = control<HTMLInputElement>('Timestamp TTL (seconds)', 'input')
    expect(ttl.min).toBe('1')
    expect(ttl.placeholder).toBe('Inherit (not sent)')
    expect(container.textContent).toContain('A TTL override sends a wsu:Timestamp on every request')
    setInput(ttl, '0')
    // 0 is not "off" at run time (it means the 300 s default), so it is not written.
    expect(payload()?.override_fields ?? []).not.toContain('soap.ws_security.timestamp.ttl_seconds')
    setInput(ttl, '60')
    expect(payload()?.soap?.ws_security?.timestamp).toEqual({ ttl_seconds: 60 })

    expect(container.querySelector('[data-testid="soap-token-needs-username"]')).toBeNull()
    setSelect(control<HTMLSelectElement>('Include nonce', 'select'), 'true')
    expect(container.querySelector('[data-testid="soap-token-needs-username"]')?.textContent).toContain('username and password')
  })

  it('turns a script timestamp off by listing the block with no value, and back on or to inherit', () => {
    const withTimestamp: RuntimeEditorGroup = {
      ...SOAP_GROUP,
      scriptConfig: { base_url: 'https://soap.example.com', soap: { version: '1.1', ws_security: { timestamp: { ttl_seconds: 60 } } } },
    }
    mount({ group: withTimestamp })
    clickTab('SOAP')
    const send = () => control<HTMLSelectElement>('Send WS-Security timestamp', 'select')
    expect(send().value).toBe('')
    expect(send().options[0].textContent).toBe('Inherit (Sent)')
    setSelect(send(), 'false')
    expect(payload()?.override_fields).toEqual(['soap.ws_security.timestamp'])
    expect(payload()?.soap?.ws_security?.timestamp).toBeUndefined()
    expect(send().value).toBe('false')
    expect(() => control<HTMLInputElement>('Timestamp TTL (seconds)', 'input')).toThrow()
    expect(container.textContent).toContain('No wsu:Timestamp is sent')

    // Sent over an inherited timestamp keeps its TTL (60 s), not the 300 s default.
    setSelect(send(), 'true')
    expect(payload()?.override_fields).toEqual(['soap.ws_security.timestamp'])
    expect(payload()?.soap?.ws_security?.timestamp).toEqual({ ttl_seconds: 60 })
    expect(control<HTMLInputElement>('Timestamp TTL (seconds)', 'input').value).toBe('60')

    setSelect(send(), '')
    expect(payload()?.override_fields ?? []).not.toContain('soap.ws_security.timestamp')
  })

  it('shows the 300 s default for an inherited timestamp without a TTL', () => {
    const inheritedTimestamp: RuntimeEditorGroup = {
      ...SOAP_GROUP,
      scriptConfig: { base_url: 'https://soap.example.com', soap: { version: '1.1', ws_security: { timestamp: {} } } },
    }
    mount({ group: inheritedTimestamp })
    clickTab('SOAP')
    expect(control<HTMLInputElement>('Timestamp TTL (seconds)', 'input').placeholder).toBe('Inherit (default 300)')
  })

  it('round-trips a stored WS-Security password as [REDACTED], clears it with "", and replaces it when typed', () => {
    const stored = runtimeDraftFromOverride({
      soap: { ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' } } },
      override_fields: ['soap.ws_security.username_token.username', 'soap.ws_security.username_token.password'],
    })
    mount({ group: SOAP_GROUP, initial: stored })
    clickTab('SOAP')
    const password = control<HTMLInputElement>('WS-Security password', 'input')
    expect(password.type).toBe('password')
    expect(password.value).toBe('')
    expect(password.placeholder).toBe('Stored secret (unchanged)')
    const username = control<HTMLInputElement>('WS-Security username', 'input')
    expect(username.value).toBe('')
    expect(username.placeholder).toBe('Stored username (unchanged)')

    // Editing a sibling sends the mask back at its listed path, so the server keeps the secret.
    setInput(control<HTMLInputElement>('Timestamp TTL (seconds)', 'input'), '60')
    expect(payload()).toEqual({
      soap: { ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' }, timestamp: { ttl_seconds: 60 } } },
      override_fields: [
        'soap.ws_security.username_token.username',
        'soap.ws_security.username_token.password',
        'soap.ws_security.timestamp.ttl_seconds',
      ],
    })

    click(button('Clear stored secret'))
    expect(payload()?.soap?.ws_security?.username_token?.password).toBe('')
    expect(payload()?.override_fields).toContain('soap.ws_security.username_token.password')

    setInput(control<HTMLInputElement>('WS-Security password', 'input'), 'n3w-pass')
    expect(payload()?.soap?.ws_security?.username_token?.password).toBe('n3w-pass')
  })

  it('keeps a stored WS-Security username and password when typed text over them is erased', () => {
    const stored = runtimeDraftFromOverride({
      soap: { ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' } } },
      override_fields: ['soap.ws_security.username_token.username', 'soap.ws_security.username_token.password'],
    })
    mount({ group: SOAP_GROUP, initial: stored })
    clickTab('SOAP')
    setInput(control<HTMLInputElement>('WS-Security password', 'input'), 'x')
    setInput(control<HTMLInputElement>('WS-Security password', 'input'), '')
    setInput(control<HTMLInputElement>('WS-Security username', 'input'), 'y')
    setInput(control<HTMLInputElement>('WS-Security username', 'input'), '')
    expect(payload()).toEqual({
      soap: { ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' } } },
      override_fields: ['soap.ws_security.username_token.username', 'soap.ws_security.username_token.password'],
    })
    expect(control<HTMLInputElement>('WS-Security password', 'input').placeholder).toBe('Stored secret (unchanged)')
    expect(control<HTMLInputElement>('WS-Security username', 'input').placeholder).toBe('Stored username (unchanged)')
  })

  it('undoes the soapenv namespace sync when the SOAP version is inherited again', () => {
    mount({ group: SOAP_GROUP })
    clickTab('SOAP')
    setSelect(control<HTMLSelectElement>('SOAP version', 'select'), '1.2')
    expect(payload()?.override_fields).toEqual(['soap.version', 'soap.namespaces'])
    setSelect(control<HTMLSelectElement>('SOAP version', 'select'), '')
    // Only the synced soapenv entry differed, so both overrides go.
    expect(latest).toBeUndefined()

    // The field's Reset to inherited does the same, and keeps a namespace the user added.
    setSelect(control<HTMLSelectElement>('SOAP version', 'select'), '1.2')
    setInput(container.querySelector('input[aria-label="New namespace prefix"]') as HTMLInputElement, 'xsi')
    setInput(container.querySelector('input[aria-label="New namespace URI"]') as HTMLInputElement, 'urn:xsi')
    click(button('Add namespace'))
    click(resetButton('soap.version')!)
    expect(payload()).toEqual({
      soap: { namespaces: { soapenv: 'http://schemas.xmlsoap.org/soap/envelope/', ord: 'urn:orders', xsi: 'urn:xsi' } },
      override_fields: ['soap.namespaces'],
    })
  })

  it('adds TLS max version with the HTTP/3 incompatibility warning, auth domain and hosts', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { version: '3' } } } })
    clickTab('HTTP transport')
    clickTab('TLS / SSL')
    expect(container.querySelector('[data-testid="tls-max-version-http3-warning"]')).toBeNull()
    setSelect(control<HTMLSelectElement>('Maximum TLS version', 'select'), '1.2')
    expect(payload()).toEqual({ http: { tls: { max_version: '1.2' } }, override_fields: ['http.tls.max_version'] })
    expect(container.querySelector('[data-testid="tls-max-version-http3-warning"]')?.textContent).toContain('HTTP/3 (QUIC) requires TLS 1.3')

    clickTab('Authentication')
    setInput(control<HTMLInputElement>('NTLM domain', 'input'), 'CORP')
    setInput(container.querySelector('input[aria-label="Auth hosts"]') as HTMLInputElement, 'shop.example.com, api.example.com:8443')
    expect(payload()?.http?.auth).toEqual({ domain: 'CORP', hosts: ['shop.example.com', 'api.example.com:8443'] })
    expect(payload()?.override_fields).toEqual(['http.tls.max_version', 'http.auth.domain', 'http.auth.hosts'])
  })

  it('warns in the TLS panel while server certificate verification is skipped', () => {
    const warning = () => container.querySelector('[data-testid="tls-skip-verify-warning"]')
    mount({ group: HTTP_GROUP })
    clickTab('HTTP Transport')
    clickTab('TLS / SSL')
    expect(warning()).toBeNull()
    const skip = () => control<HTMLSelectElement>('Skip server certificate verification', 'select')
    setSelect(skip(), 'true')
    expect(payload()?.http?.tls?.insecure_skip_verify).toBe(true)
    expect(warning()?.getAttribute('role')).toBe('alert')
    expect(warning()?.textContent).toContain('not verified')
    setSelect(skip(), 'false')
    expect(warning()).toBeNull()
  })

  it('warns in the TLS panel when a lower layer skips server certificate verification', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { tls: { insecure_skip_verify: true } } } } })
    clickTab('HTTP Transport')
    clickTab('TLS / SSL')
    expect(container.querySelector('[data-testid="tls-skip-verify-warning"]')).not.toBeNull()
  })

  it('says an empty auth hosts field inherits every host only while this layer does not override it', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Authentication')
    const hosts = () => container.querySelector('input[aria-label="Auth hosts"]') as HTMLInputElement
    expect(hosts().placeholder).toBe('Inherit (every host)')
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { auth: { hosts: ['shop.example.com'] } } } } })
    clickTab('Authentication')
    setInput(hosts(), '')
    expect(payload()?.override_fields).toEqual(['http.auth.hosts'])
    expect(hosts().value).toBe('')
    expect(hosts().placeholder).toBe('Every host (replaces the inherited hosts)')
  })

  it('adds retry, logging and cache-for-new-user overrides with catalog option values', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', error_handling: { retry_on: ['5xx'] } } } })
    clickTab('Error handling')
    setSelect(control<HTMLSelectElement>('Retry backoff strategy', 'select'), 'retry_after')
    setSelect(control<HTMLSelectElement>('Honor HTTP Retry-After header', 'select'), 'true')
    // Nothing below sets the cap: the engine's built-in 60 s applies, not 0.
    expect(control<HTMLInputElement>('Maximum Retry-After wait (ms)', 'input').placeholder).toBe('Inherit (60000)')
    setInput(control<HTMLInputElement>('Maximum Retry-After wait (ms)', 'input'), '8000')
    setSelect(control<HTMLSelectElement>('Fail open transactions on error message', 'select'), 'false')
    const retryOn429 = Array.from(container.querySelectorAll('fieldset[aria-label="Retryable failure conditions"] input')).find(input => input.parentElement?.textContent?.includes('429')) as HTMLInputElement
    expect(retryOn429).toBeTruthy()
    click(retryOn429)
    setInput(control<HTMLInputElement>('Maximum logged response bytes', 'input'), '99999999')
    expect(payload()).toEqual({
      error_handling: { retry_backoff: 'retry_after', honor_retry_after: true, retry_after_max_ms: 8000, fail_transaction_on_error_message: false, retry_on: ['5xx', '429'] },
      log: { max_response_bytes: 1048576 },
      override_fields: [
        'error_handling.retry_backoff',
        'error_handling.honor_retry_after',
        'error_handling.retry_after_max_ms',
        'error_handling.fail_transaction_on_error_message',
        'error_handling.retry_on',
        'log.max_response_bytes',
      ],
    })

    clickTab('Browser emulation')
    setSelect(control<HTMLSelectElement>('Clear cache when simulating a new user', 'select'), 'true')
    expect(payload()?.browser_emulation).toEqual({ cache: { clear_cache_for_new_user: true } })
  })

  const retryOnBox = (text: string) =>
    Array.from(container.querySelectorAll('fieldset[aria-label="Retryable failure conditions"] input')).find(input => input.parentElement?.textContent?.includes(text)) as HTMLInputElement

  it('does not let the last inherited retry condition be unticked into a silent retry-on-everything', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', error_handling: { max_retries: 3, retry_on: ['5xx'] } } } })
    clickTab('Error handling')
    const retryOn5xx = retryOnBox('5xx')
    const anyError = retryOnBox('Any error (no filter)')
    expect(retryOn5xx.checked).toBe(true)
    expect(anyError.checked).toBe(false)
    // An empty retry_on is no filter in the engine, so the only ticked condition cannot be unticked.
    expect(retryOn5xx.disabled).toBe(true)
    click(retryOn5xx)
    expect(latest).toBeUndefined()
    expect(container.querySelector('[data-testid="retry-on-hint"]')?.textContent).toContain('set Max retries to 0')

    // Retrying on every error is an explicit choice: an explicit empty list over the script's 5xx.
    click(anyError)
    expect(payload()).toEqual({ override_fields: ['error_handling.retry_on'] })
    expect(retryOnBox('Any error (no filter)').checked).toBe(true)
    expect(retryOnBox('5xx').checked).toBe(false)
    expect(retryOnBox('5xx').disabled).toBe(false)
  })

  it('shows no inherited filter as Any error and returns to it through Any error', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Error handling')
    expect(retryOnBox('Any error (no filter)').checked).toBe(true)
    click(retryOnBox('429'))
    expect(payload()).toEqual({ error_handling: { retry_on: ['429'] }, override_fields: ['error_handling.retry_on'] })
    expect(retryOnBox('Any error (no filter)').checked).toBe(false)
    expect(retryOnBox('429').disabled).toBe(true)
    // Nothing below filters retries, so Any error inherits again.
    click(retryOnBox('Any error (no filter)'))
    expect(latest).toBeUndefined()
  })
})

describe('RuntimeSettingsGroupEditor three-state booleans', () => {
  it('overrides a script true to false and Inherit returns it to the script', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { keep_alive: true, cookies_enabled: false, tls: { insecure_skip_verify: true } } } } })
    clickTab('HTTP transport')
    clickTab('Connection')
    const keepAlive = control<HTMLSelectElement>('Keep connections alive', 'select')
    expect(keepAlive.options[0].textContent).toBe('Inherit (Enabled)')
    setSelect(keepAlive, 'false')
    expect(payload()).toEqual({ http: { keep_alive: false }, override_fields: ['http.keep_alive'] })
    // The explicit false shows as Disabled, not as Inherit.
    expect(control<HTMLSelectElement>('Keep connections alive', 'select').value).toBe('false')
    setSelect(control<HTMLSelectElement>('Keep connections alive', 'select'), '')
    expect(latest).toBeUndefined()

    clickTab('Session & cache')
    const cookies = control<HTMLSelectElement>('Enable cookie jar', 'select')
    expect(cookies.options[0].textContent).toBe('Inherit (Disabled)')
    setSelect(cookies, 'true')
    expect(payload()).toEqual({ http: { cookies_enabled: true }, override_fields: ['http.cookies_enabled'] })

    clickTab('TLS / SSL')
    const skip = control<HTMLSelectElement>('Skip server certificate verification', 'select')
    expect(skip.options[0].textContent).toBe('Inherit (Enabled)')
    setSelect(skip, 'false')
    expect(payload()?.http).toEqual({ cookies_enabled: true, tls: { insecure_skip_verify: false } })

    clickTab('Request defaults')
    setSelect(control<HTMLSelectElement>('Propagate W3C traceparent header', 'select'), 'false')
    expect(payload()?.override_fields).toEqual(['http.cookies_enabled', 'http.tls.insecure_skip_verify', 'http.traceparent'])
  })

  it('keeps continue-on-error on by default and lets the group disable it or inherit again', () => {
    mount({ group: HTTP_GROUP, engineDefaults: { base_url: '', error_handling: { continue_on_error: false } } })
    clickTab('Error handling')
    const select = control<HTMLSelectElement>('Continue iteration on action error', 'select')
    expect(select.options[0].textContent).toBe('Inherit (Enabled)')
    setSelect(select, 'false')
    expect(payload()).toEqual({ error_handling: { continue_on_error: false }, override_fields: ['error_handling.continue_on_error'] })
    setSelect(control<HTMLSelectElement>('Continue iteration on action error', 'select'), '')
    expect(latest).toBeUndefined()
  })
})

describe('RuntimeSettingsGroupEditor field names', () => {
  it('names an edited field the way the effective view, preview and run report do', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Error handling')
    setSelect(control<HTMLSelectElement>(effectiveRuntimeFieldLabel('error_handling.continue_on_error'), 'select'), 'false')
    setInput(control<HTMLInputElement>(effectiveRuntimeFieldLabel('error_handling.max_retries'), 'input'), '3')
    const summary = buildEffectiveRuntimeSummary({ name: 'Api', protocol: 'http', row: payload() as RuntimeSettingsOverride })
    const reviewed = summary.categories.flatMap(category => category.entries).filter(entry => entry.provenance === 'group_override').map(entry => entry.label)
    expect(reviewed).toEqual(expect.arrayContaining(['Continue iteration on action error', 'Maximum action retries']))
    for (const label of reviewed) expect(container.textContent).toContain(label)
  })
})

describe('RuntimeSettingsGroupEditor two-state HTTP controls', () => {
  function labelTexts(): string[] {
    return Array.from(container.querySelectorAll('label')).map(label => (label.querySelector('strong, :scope > span')?.textContent || '').trim())
  }

  it('writes and resets the clear cookies override and disables it under new-user-each-iteration', () => {
    mount({ group: HTTP_GROUP })
    clickTab('HTTP Transport')
    clickTab('Session & Cache')
    const clearCookies = control<HTMLSelectElement>('Clear cookies each iteration', 'select')
    expect(clearCookies.disabled).toBe(false)
    setSelect(clearCookies, 'true')
    expect(payload()).toEqual({ http: { clear_cookies_per_iteration: true }, override_fields: ['http.clear_cookies_per_iteration'] })
    click(resetButton('http.clear_cookies_per_iteration')!)
    expect(payload()?.override_fields ?? []).not.toContain('http.clear_cookies_per_iteration')
    expect(payload()?.http?.clear_cookies_per_iteration).toBeUndefined()

    act(() => root.unmount())
    root = createRoot(container)
    // A new user each iteration starts with an empty jar anyway, so the control is disabled.
    mount({ group: HTTP_GROUP, scenarioDefault: { browser_emulation: { cache: { new_user_each_iteration: true } } } as RuntimeSettingsOverride })
    clickTab('HTTP Transport')
    clickTab('Session & Cache')
    expect(control<HTMLSelectElement>('Clear cookies each iteration', 'select').disabled).toBe(true)
  })

  it('shows only the three-state cookie, cache and trace context controls in override mode', () => {
    mount({ group: HTTP_GROUP })
    clickTab('HTTP transport')
    clickTab('Session & cache')
    const session = labelTexts()
    // The two-state checkboxes Author shows are not offered; each field is a three-state select.
    const checkboxLabels = Array.from(container.querySelectorAll('label'))
      .filter(label => label.querySelector('input[type="checkbox"]'))
      .map(label => (label.querySelector('strong, :scope > span')?.textContent || '').trim())
    for (const label of ['Enable cookie jar', 'Clear cookies each iteration', 'Enable HTTP response cache']) expect(checkboxLabels).not.toContain(label)
    expect(session).toEqual(expect.arrayContaining(['Enable cookie jar', 'Clear cookies each iteration', 'Enable HTTP response cache']))
    for (const label of ['Enable cookie jar', 'Clear cookies each iteration', 'Enable HTTP response cache']) control<HTMLSelectElement>(label, 'select')

    clickTab('Request defaults')
    const request = labelTexts()
    expect(request).not.toContain('Trace context')
    expect(request).not.toContain('Generated trace sampling')
    expect(request).toEqual(expect.arrayContaining(['Propagate W3C traceparent header', 'Mark synthesized traceparent as sampled']))
  })
})

describe('RuntimeSettingsGroupEditor provenance and reset', () => {
  it('badges a scope-wide layer with the label the host names, over script or engine defaults', () => {
    // A row for every group with no script of its own (the hosts pass their label).
    mount({
      group: { name: 'Test overrides', scriptId: 'test-overrides' },
      engineDefaults: { base_url: '' },
      overrideLabel: 'Test override',
      applicableProtocols: ['http'],
    })
    clickTab('Target & identity')
    expect(badgeText('base_url')).toBe('Script value')
    setInput(control<HTMLInputElement>('Base URL', 'input'), 'https://staging.example.com')
    expect(badgeText('base_url')).toBe('Test override')
  })

  it('badges the lower row and this layer with the labels the host names', () => {
    mount({
      group: HTTP_GROUP,
      scenarioDefault: { base_url: 'https://test.example.com' },
      overrideLabel: 'Run override',
      scenarioDefaultLabel: 'Test override',
    })
    clickTab('Target & identity')
    expect(badgeText('base_url')).toBe('Test override')
    setInput(control<HTMLInputElement>('Base URL', 'input'), 'https://run.example.com')
    expect(badgeText('base_url')).toBe('Run override')
  })

  it('badges each field by the layer that supplies it and resets one field without touching siblings', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { connect_timeout_ms: 2000 } } },
      scenarioDefault: { http: { idle_timeout_ms: 9000 }, override_fields: ['http.idle_timeout_ms'] } as RuntimeSettingsOverride,
      engineDefaults: { base_url: '', http: { tls_timeout_ms: 10000 } },
      initial: runtimeDraftFromOverride({ http: { request_timeout_ms: 5000, max_redirects: 3 }, override_fields: ['http.request_timeout_ms', 'http.max_redirects'] }),
    })
    clickTab('HTTP transport')
    clickTab('Timeouts')
    expect(badgeText('http.request_timeout_ms')).toBe('Group override')
    expect(badgeText('http.idle_timeout_ms')).toBe('Scenario default')
    expect(badgeText('http.connect_timeout_ms')).toBe('Script value')
    expect(badgeText('http.tls_timeout_ms')).toBe('Engine default')
    expect(resetButton('http.idle_timeout_ms')).toBeNull()
    const reset = resetButton('http.request_timeout_ms')
    expect(reset).toBeTruthy()
    expect(reset?.getAttribute('aria-label')).toBe('Reset to inherited (Request timeout (ms))')
    click(reset!)
    expect(payload()).toEqual({ http: { max_redirects: 3 }, override_fields: ['http.max_redirects'] })
  })

  it('labels this layer Scenario default on the scenario-defaults mount', () => {
    mount({
      group: { name: 'Scenario defaults', scriptId: 'defaults' },
      overrideLabel: 'Scenario default',
      applicableProtocols: ['http'],
      initial: runtimeDraftFromOverride({ base_url: 'https://scenario.example.com', override_fields: ['base_url'] }),
    })
    clickTab('Target & identity')
    expect(badgeText('base_url')).toBe('Scenario default')
    expect(fieldFor('base_url').getAttribute('data-provenance')).toBe('scenario_default')
  })

  it('gives a sub-editor field its badge and reset in place, not in the panel list', () => {
    mount({ group: HTTP_GROUP, initial: runtimeDraftFromOverride({ http: { page_timeout_ms: 30000, request_timeout_ms: 5000 }, override_fields: ['http.page_timeout_ms', 'http.request_timeout_ms'] }) })
    clickTab('HTTP transport')
    clickTab('Timeouts')
    // The whole-page timeout lives in the shared replay-policy editor.
    expect(badgeText('http.page_timeout_ms')).toBe('Group override')
    expect(container.querySelector('[data-testid="runtime-override-panel-list"]')).toBeNull()
    const reset = resetButton('http.page_timeout_ms')!
    expect(reset.getAttribute('aria-label')).toBe('Reset to inherited (Whole-page timeout (ms))')
    click(reset)
    expect(payload()).toEqual({ http: { request_timeout_ms: 5000 }, override_fields: ['http.request_timeout_ms'] })
  })

  it('lists overridden fields a panel has no own control for by their labels, each with Reset to inherited', () => {
    // A v1 whole http section has no single control: the list keeps it resettable.
    mount({ group: HTTP_GROUP, initial: runtimeDraftFromOverride({ http: { request_timeout_ms: 5000 } }) })
    clickTab('Request Defaults')
    const list = container.querySelector('[data-testid="runtime-override-panel-list"]')
    expect(list).toBeTruthy()
    const entry = list!.querySelector('li[data-override-path="http"]')!
    expect(entry.querySelector('.runtime-override-panel-label')?.textContent).toBe(effectiveRuntimeFieldLabel('http'))
    // The config path stays on hover.
    expect(entry.querySelector('.runtime-override-panel-label')?.getAttribute('title')).toBe('http')
    click(entry.querySelector(`button[aria-label="Reset to inherited (${effectiveRuntimeFieldLabel('http')})"]`)!)
    expect(container.querySelector('[data-testid="runtime-override-panel-list"]')).toBeNull()
  })
})

describe('RuntimeSettingsGroupEditor pacing and run logic', () => {
  it('offers open-workload arrival settings only on an open TPS workload', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', run_logic: { workload_model: 'open' }, pacing: { type: 'tps', tps: 5 } } } })
    clickTab('Iteration pacing')
    expect(container.querySelector('[data-testid="pacing-open-workload-notice"]')).toBeTruthy()
    setSelect(control<HTMLSelectElement>('Arrival process', 'select'), 'gamma')
    // Gamma arrivals fail validation without a burstiness above 0.
    expect(payload()).toEqual({ pacing: { arrival_process: 'gamma', burstiness: 1 }, override_fields: ['pacing.arrival_process', 'pacing.burstiness'] })
    // The same help as Author: the engine reads burstiness as the gamma shape, so below 1 is burstier.
    expect(container.querySelector('input[aria-label="Arrival burstiness"]')?.closest('label')?.querySelector('small')?.textContent).toBe(ARRIVAL_BURSTINESS_HELP)
    setInput(control<HTMLInputElement>('Arrival PRNG seed', 'input'), '0')
    click(button('Add rate stage'))
    expect(payload()?.pacing).toEqual({ arrival_process: 'gamma', burstiness: 1, seed: 0, rate_stages: [{ duration_seconds: 30, target_tps: 5 }] })

    clickTab('Run logic')
    setInput(control<HTMLInputElement>('Maximum in-flight iterations', 'input'), '40')
    expect(payload()?.run_logic).toEqual({ max_in_flight: 40 })
  })

  it('offers to clear leftover arrival settings on a closed workload with explicit empties', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', pacing: { type: 'tps', tps: 2, arrival_process: 'poisson', seed: 7 } as ScriptConfig['pacing'] } } })
    clickTab('Iteration pacing')
    expect(container.querySelector('select[aria-label="Arrival process"]')).toBeNull()
    expect(container.querySelector('[data-testid="pacing-open-only-settings-notice"]')).toBeTruthy()
    click(button('Clear open-workload settings'))
    expect(payload()?.override_fields).toEqual(['pacing.arrival_process', 'pacing.seed'])
  })

  it('choosing the open workload model also overrides pacing to TPS at a positive rate', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', pacing: { type: 'fixed_delay', delay_ms: 100 } } } })
    clickTab('Run logic')
    expect(container.querySelector('input[aria-label="Maximum in-flight iterations"]')).toBeNull()
    setSelect(control<HTMLSelectElement>('Workload arrival model', 'select'), 'open')
    expect(payload()).toEqual({
      run_logic: { workload_model: 'open' },
      pacing: { type: 'tps', tps: 1 },
      override_fields: ['run_logic.workload_model', 'pacing.type', 'pacing.tps'],
    })
  })

  it('edits termination mode and shows run logic blocks read-only', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', run_logic: { blocks: [{ name: 'Browse', mode: 'random', children: [{ action: 'a' }, { action: 'b' }] }] } } } })
    clickTab('Run logic')
    const termination = control<HTMLSelectElement>('Termination mode', 'select')
    expect(Array.from(termination.options).map(option => option.value)).toEqual(['', 'duration', 'iterations'])
    setSelect(termination, 'iterations')
    expect(payload()).toEqual({ run_logic: { termination_mode: 'iterations' }, override_fields: ['run_logic.termination_mode'] })
    expect(container.querySelector('[data-testid="run-logic-termination-iterations-hint"]')?.textContent).toContain("the run itself ends by the scenario's own termination setting")
    expect(container.querySelector('[data-testid="run-logic-blocks-summary"]')?.textContent).toContain('Browse · random · 2 steps')
    expect(badgeText('run_logic.blocks')).toBe('Script value')
  })

  it('shows the LLM quota editor for a group with LLM actions', () => {
    mount({ group: { ...HTTP_GROUP, scriptActions: [{ name: 'chat', type: 'llm_request' } as NonNullable<RuntimeEditorGroup['scriptActions']>[number]] } })
    clickTab('Iteration pacing')
    expect(container.querySelector('[data-testid="pacing-quota-editor"]')).toBeTruthy()
    setInput(control<HTMLInputElement>('Tokens per minute (TPM)', 'input'), '60000')
    expect(payload()).toEqual({ pacing: { quota: { tpm: 60000 } }, override_fields: ['pacing.quota.tpm'] })
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { ...HTTP_GROUP, scriptActions: [] } })
    clickTab('Iteration pacing')
    expect(container.querySelector('[data-testid="pacing-quota-editor"]')).toBeNull()
  })

  it('writes the AIMD toggle and clamps the headroom ratio to 1', () => {
    mount({ group: { ...HTTP_GROUP, scriptActions: [{ name: 'chat', type: 'llm_request' } as NonNullable<RuntimeEditorGroup['scriptActions']>[number]] } })
    clickTab('Iteration Pacing')
    const aimd = container.querySelector<HTMLSelectElement>('[data-testid="pacing-quota-editor"] select[aria-label*="AIMD"]')!
    expect(aimd).toBeTruthy()
    setSelect(aimd, 'true')
    setInput(control<HTMLInputElement>('Headroom ratio', 'input'), '2')
    expect(payload()).toEqual({
      pacing: { quota: { adaptive_aimd: true, headroom_ratio: 1 } },
      override_fields: ['pacing.quota.adaptive_aimd', 'pacing.quota.headroom_ratio'],
    })
    setSelect(aimd, '')
    expect(payload()).toEqual({ pacing: { quota: { headroom_ratio: 1 } }, override_fields: ['pacing.quota.headroom_ratio'] })
  })

  it('offers the LLM quota editor when the host does not know the script actions', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Iteration pacing')
    expect(container.querySelector('[data-testid="pacing-quota-editor"]')).toBeTruthy()
  })

  it('Pacing Inherit keeps a quota TPM override, which applies in every pacing mode', () => {
    mount({ group: { ...HTTP_GROUP, scriptActions: [{ name: 'chat', type: 'llm_request' } as NonNullable<RuntimeEditorGroup['scriptActions']>[number]] } })
    clickTab('Iteration pacing')
    setSelect(control<HTMLSelectElement>('Pacing mode', 'select'), 'fixed_delay')
    setInput(control<HTMLInputElement>('Tokens per minute (TPM)', 'input'), '60000')
    expect(payload()?.override_fields).toEqual(['pacing.type', 'pacing.quota.tpm'])
    setSelect(control<HTMLSelectElement>('Pacing mode', 'select'), '')
    expect(payload()).toEqual({ pacing: { quota: { tpm: 60000 } }, override_fields: ['pacing.quota.tpm'] })
  })

  it('Pacing Inherit resets only the pacing-type leaves and keeps arrival overrides', () => {
    mount({
      group: HTTP_GROUP,
      initial: runtimeDraftFromOverride({
        pacing: { type: 'fixed_delay', delay_ms: 2000, tps: 4, arrival_process: 'poisson', burstiness: 2, seed: 7, rate_stages: [{ duration_seconds: 30, target_tps: 5 }] } as RuntimeSettingsOverride['pacing'],
        override_fields: ['pacing.type', 'pacing.delay_ms', 'pacing.tps', 'pacing.arrival_process', 'pacing.burstiness', 'pacing.seed', 'pacing.rate_stages'],
      }),
    })
    clickTab('Iteration pacing')
    setSelect(control<HTMLSelectElement>('Pacing mode', 'select'), '')
    expect(payload()).toEqual({
      pacing: { arrival_process: 'poisson', burstiness: 2, seed: 7, rate_stages: [{ duration_seconds: 30, target_tps: 5 }] },
      override_fields: ['pacing.arrival_process', 'pacing.burstiness', 'pacing.seed', 'pacing.rate_stages'],
    })
  })

  it('offers exponential think time through the one think time mode control', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Think time')
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), 'exponential')
    expect(payload()?.think_time).toMatchObject({ type: 'exponential', distribution: 'exponential' })
    // The distribution has no select of its own, so no path can pair another type with it.
    expect(container.querySelector('.runtime-override-field[data-override-path="think_time.distribution"]')).toBeNull()
    expect(() => control<HTMLSelectElement>('Random distribution', 'select')).toThrow()
    // The pair is one control: no separate distribution row in the panel list.
    expect(container.querySelectorAll('[data-override-path="think_time.distribution"]')).toHaveLength(0)
  })

  it('shows the floor and cap base for exponential think time over inherited gaussian bounds', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', think_time: { type: 'gaussian', mean_ms: 1000, std_ms: 200, min_ms: 500, max_ms: 3000 } } } })
    clickTab('Think Time')
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), 'exponential')
    expect(container.querySelector('.runtime-override-field[data-override-path="think_time.std_ms"]')).toBeNull()
    const min = fieldFor('think_time.min_ms').querySelector('input')!
    const capBase = control<HTMLInputElement>('Cap base (ms)', 'input')
    expect(min.placeholder).toBe('Inherit (500)')
    expect(capBase.placeholder).toBe('Inherit (3000)')
    expect(fieldFor('think_time.max_ms').querySelector('[data-testid="think-time-exponential-cap-help"]')?.textContent).toContain('12000 ms')
    setInput(capBase, '2500')
    expect(payload()?.think_time).toMatchObject({ type: 'exponential', max_ms: 2500 })
    expect(payload()?.override_fields).toContain('think_time.max_ms')
    expect(payload()?.override_fields).not.toContain('think_time.min_ms')
  })
})

describe('RuntimeSettingsGroupEditor review fixes', () => {
  it('drops the exponential distribution when think time moves to another type', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Think time')
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), 'exponential')
    expect(payload()?.think_time).toMatchObject({ type: 'exponential', distribution: 'exponential' })
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), 'fixed')
    // This layer set the distribution, so it returns to inherited (none).
    expect(payload()?.think_time?.type).toBe('fixed')
    expect(payload()?.think_time).not.toHaveProperty('distribution')
    expect(payload()?.override_fields).not.toContain('think_time.distribution')
  })

  it('writes an explicit empty distribution over an inherited exponential one', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', think_time: { type: 'exponential', distribution: 'exponential', mean_ms: 1000 } as NonNullable<ScriptConfig['think_time']> } } })
    clickTab('Think time')
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), 'gaussian')
    expect(payload()?.think_time?.type).toBe('gaussian')
    expect(payload()?.override_fields).toContain('think_time.distribution')
    expect((payload()?.think_time as { distribution?: string } | undefined)?.distribution ?? '').toBe('')
  })

  it('keeps a uniform distribution only for the uniform type', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', think_time: { type: 'uniform', distribution: 'uniform', min_ms: 10, max_ms: 20 } as NonNullable<ScriptConfig['think_time']> } } })
    clickTab('Think time')
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), 'fixed')
    expect(payload()?.override_fields).toContain('think_time.distribution')
    expect((payload()?.think_time as { distribution?: string } | undefined)?.distribution ?? '').toBe('')
  })

  it('shows clear cache for a new user as enabled when no layer sets it', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Browser emulation')
    expect(control<HTMLSelectElement>('Clear cache when simulating a new user', 'select').options[0].textContent).toBe('Inherit (Enabled)')
  })

  it('resets both cache paths from the HTTP cache field reset', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', browser_emulation: { cache: { simulate_cache: true } } } as ScriptConfig } })
    clickTab('HTTP transport')
    clickTab('Session & cache')
    setSelect(control<HTMLSelectElement>('Enable HTTP response cache', 'select'), 'false')
    expect(payload()?.override_fields).toEqual(expect.arrayContaining(['http.cache_enabled', 'browser_emulation.cache.simulate_cache']))
    click(resetButton('http.cache_enabled')!)
    expect(latest).toBeUndefined()
    expect(control<HTMLSelectElement>('Enable HTTP response cache', 'select').value).toBe('')
    expect(resetButton('http.cache_enabled')).toBeNull()
  })

  it('clears the paired simulate_cache override from the Summary HTTP transport reset', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', browser_emulation: { cache: { simulate_cache: true } } } as ScriptConfig },
      initial: runtimeDraftFromOverride({ pacing: { type: 'fixed_delay', delay_ms: 250 }, override_fields: ['pacing'] } as RuntimeSettingsOverride),
    })
    clickTab('HTTP transport')
    clickTab('Session & cache')
    setSelect(control<HTMLSelectElement>('Enable HTTP response cache', 'select'), 'false')
    expect(payload()?.override_fields).toEqual(expect.arrayContaining(['http.cache_enabled', 'browser_emulation.cache.simulate_cache']))
    clickTab('Summary')
    click(container.querySelector('button[aria-label="Reset to inherited (HTTP transport)"]')!)
    expect(payload()?.override_fields).toEqual(['pacing'])
    expect(payload()?.browser_emulation).toBeUndefined()
    expect(payload()?.http).toBeUndefined()
  })

  it('leaves a whole v1 browser emulation section to its own row, not the HTTP transport row', () => {
    const v1 = { browser_emulation: { mode: 'specific', cache: { simulate_cache: true } } } as RuntimeSettingsOverride
    mount({ group: HTTP_GROUP, initial: runtimeDraftFromOverride(v1) })
    clickTab('Summary')
    // The v1 section covers simulate_cache, but no HTTP setting is overridden.
    expect(container.querySelector('button[aria-label="Reset to inherited (HTTP transport)"]')).toBeNull()
    expect(latest).toBeUndefined()
  })

  it('counts a partial simulate_cache leaf under the HTTP transport row', () => {
    mount({
      group: HTTP_GROUP,
      initial: runtimeDraftFromOverride({ browser_emulation: { mode: 'specific', cache: { simulate_cache: false } }, override_fields: ['browser_emulation.mode', 'browser_emulation.cache.simulate_cache'] } as RuntimeSettingsOverride),
    })
    clickTab('Summary')
    click(container.querySelector('button[aria-label="Reset to inherited (HTTP transport)"]')!)
    expect(payload()?.override_fields).toEqual(['browser_emulation.mode'])
    expect(payload()?.browser_emulation).toEqual({ mode: 'specific' })
  })

  it('leaves a whole listed browser emulation section alone when the HTTP row lists the whole http section', () => {
    mount({
      group: HTTP_GROUP,
      initial: runtimeDraftFromOverride({
        http: { request_timeout_ms: 30000 },
        browser_emulation: { mode: 'specific', cache: { simulate_cache: true } },
        override_fields: ['http', 'browser_emulation'],
      } as RuntimeSettingsOverride),
    })
    clickTab('Summary')
    click(container.querySelector('button[aria-label="Reset to inherited (HTTP transport)"]')!)
    expect(payload()?.override_fields).toEqual(['browser_emulation'])
    expect(payload()?.browser_emulation).toEqual({ mode: 'specific', cache: { simulate_cache: true } })
  })

  it('marks the HTTP cache field overridden when only simulate_cache is overridden', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', browser_emulation: { cache: { simulate_cache: true } } } as ScriptConfig },
      initial: runtimeDraftFromOverride({ browser_emulation: { cache: { simulate_cache: false } }, override_fields: ['browser_emulation.cache.simulate_cache'] } as RuntimeSettingsOverride),
    })
    clickTab('HTTP transport')
    clickTab('Session & cache')
    expect(badgeText('http.cache_enabled')).toBe('Group override')
    click(resetButton('http.cache_enabled')!)
    expect(latest).toBeUndefined()
  })

  it('does not drop a namespace when a prefix is edited into a duplicate or empty one', () => {
    mount({ group: SOAP_GROUP })
    clickTab('SOAP')
    const prefix2 = () => container.querySelector('input[aria-label="Namespace 2 prefix"]') as HTMLInputElement
    setInput(prefix2(), 'soapenv')
    expect(latest).toBeUndefined()
    expect(prefix2().value).toBe('soapenv')
    expect(container.querySelector('[data-testid="soap-namespace-prefix-error-1"]')?.textContent).toContain('already used')
    setInput(prefix2(), '')
    expect(latest).toBeUndefined()
    expect(container.querySelector('[data-testid="soap-namespace-prefix-error-1"]')?.textContent).toContain('required')
    setInput(prefix2(), 'ord2')
    expect(payload()?.soap?.namespaces).toEqual({ soapenv: 'http://schemas.xmlsoap.org/soap/envelope/', ord2: 'urn:orders' })
    expect(container.querySelector('[data-testid="soap-namespace-prefix-error-1"]')).toBeNull()
  })

  it('offers the LLM quota editor on scenario- and test-wide mounts', () => {
    mount({ group: { name: 'Scenario defaults', scriptId: 'defaults' }, applicableProtocols: ['http'] })
    clickTab('Iteration pacing')
    expect(container.querySelector('[data-testid="pacing-quota-editor"]')).toBeTruthy()
    setInput(control<HTMLInputElement>('Tokens per minute (TPM)', 'input'), '60000')
    expect(payload()).toEqual({ pacing: { quota: { tpm: 60000 } }, override_fields: ['pacing.quota.tpm'] })
    act(() => root.unmount())
    root = createRoot(container)
    latest = undefined
    mount({ group: { name: 'Scenario defaults', scriptId: 'defaults' }, applicableProtocols: ['http'], scopeUsesLLMActions: false })
    clickTab('Iteration pacing')
    expect(container.querySelector('[data-testid="pacing-quota-editor"]')).toBeNull()
  })
})

describe('RuntimeSettingsGroupEditor HTTP credential lifecycle', () => {
  const storedAuth = () => runtimeDraftFromOverride({
    http: {
      auth: { type: 'basic', username: '[REDACTED]', password: '[REDACTED]', token: '[REDACTED]' },
      proxy: { username: '[REDACTED]', password: '[REDACTED]' },
    } as RuntimeSettingsOverride['http'],
    override_fields: ['http.auth.type', 'http.auth.username', 'http.auth.password', 'http.auth.token', 'http.proxy.username', 'http.proxy.password'],
  })

  it('shows masked HTTP credentials as placeholders and replaces them with only the typed text', () => {
    mount({ group: HTTP_GROUP, initial: storedAuth() })
    clickTab('HTTP transport')
    clickTab('Authentication')
    const password = control<HTMLInputElement>('Authentication password', 'input')
    expect(password.type).toBe('password')
    expect(password.value).toBe('')
    expect(password.placeholder).toBe('Stored secret (unchanged)')
    const username = control<HTMLInputElement>('Authentication username', 'input')
    expect(username.value).toBe('')
    expect(username.placeholder).toBe('Stored value (unchanged)')

    setInput(control<HTMLInputElement>('Authentication password', 'input'), 'new')
    setInput(control<HTMLInputElement>('Bearer token', 'input'), 'tok')
    setInput(control<HTMLInputElement>('Authentication username', 'input'), 'alice')
    expect(payload()?.http?.auth).toEqual({ type: 'basic', username: 'alice', password: 'new', token: 'tok' })

    clickTab('Proxy')
    setInput(control<HTMLInputElement>('Proxy password', 'input'), 'pp')
    expect(payload()?.http?.proxy).toEqual({ username: '[REDACTED]', password: 'pp' })
  })

  it('restores the mask when typed text over a stored HTTP credential is erased', () => {
    mount({ group: HTTP_GROUP, initial: storedAuth() })
    clickTab('HTTP transport')
    clickTab('Authentication')
    for (const label of ['Authentication password', 'Bearer token', 'Authentication username']) {
      setInput(control<HTMLInputElement>(label, 'input'), 'x')
      setInput(control<HTMLInputElement>(label, 'input'), '')
    }
    clickTab('Proxy')
    for (const label of ['Proxy password', 'Proxy username']) {
      setInput(control<HTMLInputElement>(label, 'input'), 'x')
      setInput(control<HTMLInputElement>(label, 'input'), '')
    }
    expect(payload()).toEqual(buildRuntimeSettingsPayload(storedAuth()!))
  })

  it('Clear stored secret sends an explicit empty HTTP credential', () => {
    mount({ group: HTTP_GROUP, initial: storedAuth() })
    clickTab('HTTP transport')
    clickTab('Authentication')
    const clear = fieldFor('http.auth.password').querySelector('.runtime-override-secret-clear') as HTMLButtonElement
    click(clear)
    expect(payload()?.http?.auth?.password).toBe('')
    expect(payload()?.override_fields).toContain('http.auth.password')
    clickTab('Proxy')
    click(fieldFor('http.proxy.password').querySelector('.runtime-override-secret-clear') as HTMLButtonElement)
    expect(payload()?.http?.proxy?.password).toBe('')
    expect(payload()?.override_fields).toContain('http.proxy.password')
  })
})

describe('RuntimeSettingsGroupEditor think time Inherit', () => {
  it('Distribution Inherit resets only the type leaves and keeps the multiplier override', () => {
    mount({
      group: HTTP_GROUP,
      initial: runtimeDraftFromOverride({
        think_time: { type: 'fixed', mean_ms: 1000, multiplier: 2 } as RuntimeSettingsOverride['think_time'],
        override_fields: ['think_time.type', 'think_time.mean_ms', 'think_time.multiplier'],
      }),
    })
    clickTab('Think time')
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), '')
    expect(payload()).toEqual({ think_time: { multiplier: 2 }, override_fields: ['think_time.multiplier'] })
  })

  it('Think time mode Inherit returns the random distribution it owns, and the field reset matches', () => {
    mount({
      group: HTTP_GROUP,
      initial: runtimeDraftFromOverride({
        think_time: { type: 'uniform', min_ms: 1, max_ms: 5, distribution: 'uniform', limit_ms: 5000 } as RuntimeSettingsOverride['think_time'],
        override_fields: ['think_time.type', 'think_time.min_ms', 'think_time.max_ms', 'think_time.distribution', 'think_time.limit_ms'],
      }),
    })
    clickTab('Think time')
    click(resetButton('think_time.type')!)
    expect(payload()).toEqual({
      think_time: { limit_ms: 5000 },
      override_fields: ['think_time.limit_ms'],
    })
  })

  it('Distribution Inherit drops the distribution the exponential type forced', () => {
    mount({ group: HTTP_GROUP })
    clickTab('Think time')
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), 'exponential')
    setSelect(control<HTMLSelectElement>('Think time mode', 'select'), '')
    expect(latest).toBeUndefined()
  })
})

describe('RuntimeSettingsGroupEditor v1 whole-section rows', () => {
  it('shows the engine default as Inherit for a tri-state a v1 http section omits', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { keep_alive: false, cookies_enabled: false } } },
      initial: runtimeDraftFromOverride({ http: { request_timeout_ms: 5000 } as RuntimeSettingsOverride['http'] }),
    })
    clickTab('HTTP transport')
    clickTab('Connection')
    const keepAlive = control<HTMLSelectElement>('Keep connections alive', 'select')
    expect(keepAlive.value).toBe('')
    // The v1 section replaces the script's http, so the engine default (enabled) runs.
    expect(keepAlive.options[0].textContent).toBe('Inherit (Enabled)')
    clickTab('Session & cache')
    expect(control<HTMLSelectElement>('Enable cookie jar', 'select').options[0].textContent).toBe('Inherit (Enabled)')
  })

  it('keeps keep-alive inherited and enabled after a leaf reset splits a v1 http section', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { keep_alive: false, cookies_enabled: false } } },
      initial: runtimeDraftFromOverride({ http: { request_timeout_ms: 5000, max_redirects: 3 } as RuntimeSettingsOverride['http'] }),
    })
    clickTab('HTTP transport')
    clickTab('Connection')
    click(resetButton('http.max_redirects')!)
    // The split lists keep_alive with no value; Go applies nil, which keeps it on.
    const keepAlive = control<HTMLSelectElement>('Keep connections alive', 'select')
    expect(keepAlive.value).toBe('')
    expect(keepAlive.options[0].textContent).toBe('Inherit (Enabled)')
    clickTab('Session & cache')
    const cookies = control<HTMLSelectElement>('Enable cookie jar', 'select')
    expect(cookies.value).toBe('')
    expect(cookies.options[0].textContent).toBe('Inherit (Enabled)')
  })

  it('keeps continue on error inherited and enabled after a leaf reset splits a v1 error_handling section', () => {
    mount({
      group: HTTP_GROUP,
      initial: runtimeDraftFromOverride({ error_handling: { max_retries: 2, retry_delay_ms: 100 } as RuntimeSettingsOverride['error_handling'] }),
    })
    clickTab('Error handling')
    click(resetButton('error_handling.max_retries')!)
    const select = control<HTMLSelectElement>('Continue iteration on action error', 'select')
    expect(select.value).toBe('')
    expect(select.options[0].textContent).toBe('Inherit (Enabled)')
    // A plain bool listed with no value applies as false: an explicit Disabled.
    expect(control<HTMLSelectElement>('Honor HTTP Retry-After header', 'select').value).toBe('false')
  })
})

describe('RuntimeSettingsGroupEditor plain-bool reload', () => {
  it('reads a saved Disabled plain-bool override back as Disabled, not Inherit', () => {
    // The server drops false (omitempty) and keeps the path in override_fields.
    mount({
      group: {
        ...HTTP_GROUP,
        scriptConfig: { base_url: '', error_handling: { honor_retry_after: true }, http: { tls: { insecure_skip_verify: true } } },
      },
      initial: runtimeDraftFromOverride({ override_fields: ['error_handling.honor_retry_after', 'http.tls.insecure_skip_verify'] }),
    })
    clickTab('Error handling')
    expect(control<HTMLSelectElement>('Honor HTTP Retry-After header', 'select').value).toBe('false')
    expect(badgeText('error_handling.honor_retry_after')).toBe('Group override')
    // Inherit is a real change back to the script's Enabled.
    setSelect(control<HTMLSelectElement>('Honor HTTP Retry-After header', 'select'), '')
    expect(payload()?.override_fields).toEqual(['http.tls.insecure_skip_verify'])
    clickTab('HTTP transport')
    clickTab('TLS / SSL')
    expect(control<HTMLSelectElement>('Skip server certificate verification', 'select').value).toBe('false')
  })

  it('keeps a listed *bool path with no value as Inherit', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { keep_alive: false } } },
      initial: runtimeDraftFromOverride({ override_fields: ['http.keep_alive'] }),
    })
    clickTab('HTTP transport')
    clickTab('Connection')
    expect(control<HTMLSelectElement>('Keep connections alive', 'select').value).toBe('')
  })
})

describe('RuntimeSettingsGroupEditor v1 section credentials', () => {
  // The backend applies a v1 section, or a listed section ancestor, whole: a
  // credential it omits is cleared for the run, not inherited.
  const scriptWithCredentials: RuntimeEditorGroup = {
    ...HTTP_GROUP,
    scriptConfig: {
      base_url: '',
      http: {
        auth: { type: 'basic', username: 'script-user', password: '{{secret.SCRIPT_PASS}}', token: '{{secret.SCRIPT_TOKEN}}' },
        proxy: { url: 'http://proxy.test:8080', username: 'proxy-user', password: '{{secret.PROXY_PASS}}' },
      },
    } as ScriptConfig,
  }
  const expectCleared = () => {
    clickTab('HTTP transport')
    clickTab('Authentication')
    for (const label of ['Authentication password', 'Bearer token', 'Authentication username']) {
      expect(control<HTMLInputElement>(label, 'input').placeholder).toBe('Cleared')
    }
    expect(Array.from(container.querySelectorAll('[data-http-subtab-panel="authentication"] button')).some(b => (b.textContent || '').trim() === 'Override with no value')).toBe(false)
  }

  it('reads credentials a v1 http row omits as Cleared, not inherited', () => {
    mount({ group: scriptWithCredentials, initial: runtimeDraftFromOverride({ http: { request_timeout_ms: 5000 } as RuntimeSettingsOverride['http'] }) })
    expectCleared()
    clickTab('Proxy')
    for (const label of ['Proxy password', 'Proxy username']) {
      expect(control<HTMLInputElement>(label, 'input').placeholder).toBe('Cleared')
    }
  })

  it('reads credentials a listed section ancestor omits as Cleared', () => {
    mount({
      group: scriptWithCredentials,
      initial: runtimeDraftFromOverride({ http: { auth: { type: 'basic' } } as RuntimeSettingsOverride['http'], override_fields: ['http.auth'] }),
    })
    expectCleared()
  })

  it('does not echo a password typed into a v1 http row in the panel list', () => {
    mount({ group: HTTP_GROUP, initial: runtimeDraftFromOverride({ http: { request_timeout_ms: 5000 } as RuntimeSettingsOverride['http'] }) })
    clickTab('HTTP transport')
    clickTab('Authentication')
    setInput(control<HTMLInputElement>('Authentication password', 'input'), 'hunter2secret')
    clickTab('Proxy')
    setInput(control<HTMLInputElement>('Proxy password', 'input'), 'proxysecret')
    expect(payload()?.http?.auth?.password).toBe('hunter2secret')
    for (const sub of ['Request defaults', 'Authentication', 'Proxy', 'Connection', 'Timeouts']) {
      clickTab(sub)
      const text = container.textContent || ''
      expect(text).not.toContain('hunter2secret')
      expect(text).not.toContain('proxysecret')
    }
    clickTab('Request defaults')
    const entry = container.querySelector('[data-testid="runtime-override-panel-list"] li[data-override-path="http"]')
    expect(entry?.querySelector('.runtime-override-panel-value')?.textContent).toBe('Whole section replaced')
  })
})

describe('RuntimeSettingsGroupEditor pacing field reset', () => {
  it('the Pacing badge reset removes the delay, interval and TPS leaves like Inherit', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', pacing: { type: 'random_delay', min_delay_ms: 100, max_delay_ms: 200 } } as ScriptConfig },
      initial: runtimeDraftFromOverride({
        pacing: { type: 'random_delay', min_delay_ms: 1000, max_delay_ms: 3000, arrival_process: 'poisson' } as RuntimeSettingsOverride['pacing'],
        override_fields: ['pacing.type', 'pacing.min_delay_ms', 'pacing.max_delay_ms', 'pacing.arrival_process'],
      }),
    })
    clickTab('Iteration pacing')
    click(resetButton('pacing.type')!)
    expect(payload()).toEqual({ pacing: { arrival_process: 'poisson' }, override_fields: ['pacing.arrival_process'] })
  })
})

describe('RuntimeSettingsGroupEditor explicit zero and empty overrides', () => {
  it('reads a saved 0 retries and an unticked auto-detect back as themselves after reload', () => {
    // The server drops 0 and false (omitempty) and keeps the paths listed.
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', error_handling: { max_retries: 3 }, web_runtime: { data_formatting: { auto_detect: true } } } },
      initial: runtimeDraftFromOverride({ error_handling: {}, web_runtime: { data_formatting: {} }, override_fields: ['error_handling.max_retries', 'web_runtime.data_formatting.auto_detect'] }),
    })
    clickTab('Error handling')
    expect(control<HTMLInputElement>('Maximum action retries', 'input').value).toBe('0')
    expect(badgeText('error_handling.max_retries')).toBe('Group override')
    clickTab('Web/HTTP')
    const autoDetect = container.querySelector('[data-override-path="web_runtime.data_formatting.auto_detect"] select') as HTMLSelectElement
    expect(autoDetect.value).toBe('false')
    expect(badgeText('web_runtime.data_formatting.auto_detect')).toBe('Group override')
  })

  it('reads a saved 0 latency back as 0 over a non-zero script latency', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', web_runtime: { network_simulation: { latency_ms: 100 } } } },
      initial: runtimeDraftFromOverride({ web_runtime: { network_simulation: {} }, override_fields: ['web_runtime.network_simulation.latency_ms'] }),
    })
    clickTab('Web/HTTP')
    expect(control<HTMLInputElement>('Latency (ms)', 'input').value).toBe('0')
  })

  it('keeps the inherited auto-detect under a v1 row that does not set it', () => {
    mount({
      group: { ...HTTP_GROUP, scriptConfig: { base_url: '', web_runtime: { data_formatting: { auto_detect: true } } } },
      initial: runtimeDraftFromOverride({ web_runtime: { source_ips: ['10.0.0.1'] } }),
    })
    clickTab('Web/HTTP')
    const autoDetect = container.querySelector('[data-override-path="web_runtime.data_formatting.auto_detect"] select') as HTMLSelectElement
    expect(autoDetect.value).toBe('')
    expect(autoDetect.options[0].textContent).toBe('Inherit (Enabled)')
  })

  it('removes the last inherited header as an explicit empty list, not a return to the script headers', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { default_header_list: [{ name: 'X-Script', value: '1' }] } } } })
    clickTab('HTTP transport')
    clickTab('Request defaults')
    click(container.querySelector('[aria-label="Remove header 1"]')!)
    expect(latest?.override_fields).toEqual(expect.arrayContaining(['http.default_header_list', 'http.default_headers']))
    expect(latest?.http?.default_header_list ?? []).toEqual([])
    expect(container.querySelector('[aria-label="Remove header 1"]')).toBeNull()
  })

  it('removes the last inherited pinned cookie as an explicit empty list', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { default_header_list: [{ name: 'Cookie', value: 'route=a', enabled: true }] } } } })
    clickTab('HTTP transport')
    clickTab('Session & cache')
    click(container.querySelector('[aria-label="Remove pinned cookie 1"]')!)
    expect(latest?.override_fields).toEqual(expect.arrayContaining(['http.default_header_list']))
    expect(container.querySelector('[aria-label="Remove pinned cookie 1"]')).toBeNull()
  })

  it('turns a pinned HTTP version or auth scheme off with an explicit empty choice, and names what Inherit inherits', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { version: '2', auth: { type: 'ntlm' }, proxy_mode: 'pac', tls: { min_version: '1.2' } } } } })
    clickTab('HTTP transport')
    clickTab('Connection')
    const version = control<HTMLSelectElement>('HTTP protocol version', 'select')
    expect(version.options[0].textContent).toBe('Inherit (HTTP/2 required (no fallback))')
    setSelect(version, optionByText(version, 'Auto-negotiate (HTTP/2 or HTTP/1.1)').value)
    expect(latest?.override_fields).toEqual(['http.version'])
    expect(payload()?.http?.version ?? '').toBe('')
    expect(control<HTMLSelectElement>('HTTP protocol version', 'select').selectedOptions[0].textContent).toBe('Auto-negotiate (HTTP/2 or HTTP/1.1)')
    setSelect(control<HTMLSelectElement>('HTTP protocol version', 'select'), '')
    expect(latest).toBeUndefined()

    clickTab('Authentication')
    const auth = control<HTMLSelectElement>('Authentication scheme', 'select')
    expect(auth.options[0].textContent).toBe('Inherit (NTLM)')
    setSelect(auth, optionByText(auth, 'None').value)
    expect(latest?.override_fields).toEqual(['http.auth.type'])
    expect(control<HTMLSelectElement>('Authentication scheme', 'select').selectedOptions[0].textContent).toBe('None')

    clickTab('Proxy')
    expect(control<HTMLSelectElement>('Proxy mode', 'select').options[0].textContent).toBe('Inherit (PAC script)')
    clickTab('TLS / SSL')
    expect(control<HTMLSelectElement>('Minimum TLS version', 'select').options[0].textContent).toBe('Inherit (1.2)')
  })

  it('returns a timeout typed as 0 to inherited instead of storing an override the protocols ignore', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { request_timeout_ms: 5000 } } } })
    clickTab('HTTP transport')
    clickTab('Timeouts')
    const timeout = control<HTMLInputElement>('Request timeout (ms)', 'input')
    expect(timeout.min).toBe('1')
    setInput(timeout, '2500')
    expect(latest?.override_fields).toEqual(['http.request_timeout_ms'])
    setInput(control<HTMLInputElement>('Request timeout (ms)', 'input'), '0')
    expect(latest?.override_fields ?? []).not.toContain('http.request_timeout_ms')
  })
})

function optionByText(select: HTMLSelectElement, text: string): HTMLOptionElement {
  const option = Array.from(select.options).find(candidate => (candidate.textContent || '').trim() === text)
  if (!option) throw new Error(`option not found: ${text}`)
  return option
}

describe('RuntimeSettingsGroupEditor inherited list and map units', () => {
  const THREE_CHECKS = [{ text: 'error' }, { text: 'denied' }, { text: 'timeout' }]
  const checksGroup = (web: NonNullable<ScriptConfig['web_runtime']>): RuntimeEditorGroup => ({
    ...HTTP_GROUP,
    scriptConfig: { base_url: '', web_runtime: web },
  })

  it('shows inherited content checks and seeds the first added check from them', () => {
    mount({ group: checksGroup({ content_checks: THREE_CHECKS }) })
    clickTab('Web/HTTP')
    const inherited = container.querySelector('[data-testid="web-content-checks-inherited"]')
    expect(inherited?.querySelectorAll('li')).toHaveLength(3)
    expect(inherited?.textContent).toContain('denied')
    click(button('Add content check'))
    expect(payload()?.web_runtime?.content_checks).toEqual([...THREE_CHECKS, {}])
    expect(payload()?.override_fields).toEqual(['web_runtime.content_checks'])
  })

  it('keeps an explicit empty list when the last check is removed, whatever else the section sets', () => {
    for (const initial of [
      runtimeDraftFromOverride({ web_runtime: { content_checks: [{ text: 'mine' }] }, override_fields: ['web_runtime.content_checks'] }),
      runtimeDraftFromOverride({ web_runtime: { content_checks: [{ text: 'mine' }], source_ips: ['10.0.0.1'] }, override_fields: ['web_runtime.content_checks', 'web_runtime.source_ips'] }),
    ]) {
      latest = undefined
      mount({ group: checksGroup({ content_checks: THREE_CHECKS }), initial })
      clickTab('Web/HTTP')
      click(button('Remove'))
      const after = latest as ScenarioRuntimeSettingsDraft | undefined
      expect(after?.override_fields).toContain('web_runtime.content_checks')
      expect(after?.web_runtime?.content_checks).toEqual([])
      expect(container.querySelector('[data-testid="web-content-checks-none"]')?.textContent).toContain('replaces the 3 inherited')
      act(() => root.unmount())
      root = createRoot(container)
    }
  })

  it('reads a stored empty list back as an explicit none and resets it to the inherited checks', () => {
    // The server drops the empty list (omitempty) and keeps the path listed.
    mount({ group: checksGroup({ content_checks: THREE_CHECKS }), initial: runtimeDraftFromOverride({ web_runtime: {}, override_fields: ['web_runtime.content_checks'] }) })
    clickTab('Web/HTTP')
    const none = container.querySelector('[data-testid="web-content-checks-none"]')
    expect(none).not.toBeNull()
    click(none!.querySelector('button')!)
    expect(latest).toBeUndefined()
    expect(container.querySelector('[data-testid="web-content-checks-inherited"]')?.querySelectorAll('li')).toHaveLength(3)
  })

  it('shows inherited source IPs and network profiles and copies them on request', () => {
    mount({ group: checksGroup({ source_ips: ['10.1.1.1'], network_profiles: [{ name: 'lte', weight: 2 }] }) })
    clickTab('Web/HTTP')
    expect(container.querySelector('[data-testid="web-source-ips-inherited"]')?.textContent).toContain('Inherited source IPs (1)')
    expect(control<HTMLInputElement>('Source IPs', 'input').placeholder).toBe('Inherit (10.1.1.1)')
    click(button('Add network profile'))
    // A new profile row starts in custom mode, so it shapes as entered.
    expect(payload()?.web_runtime?.network_profiles).toEqual([{ name: 'lte', weight: 2 }, { name: '', weight: 1, mode: 'custom' }])
    click(button('Edit inherited source IPs here'))
    expect(payload()?.web_runtime?.source_ips).toEqual(['10.1.1.1'])
  })

  it('names each inherited list\'s Reset to inherited and Edit inherited action and sizes them as tap targets', () => {
    mount({
      group: checksGroup({ source_ips: ['10.1.1.1'], content_checks: THREE_CHECKS, download_filters: { hosts: ['cdn.example.com'] } }),
      initial: runtimeDraftFromOverride({
        web_runtime: { source_ips: ['10.2.2.2'] },
        override_fields: ['web_runtime.source_ips', 'web_runtime.content_checks'],
      }),
    })
    clickTab('Web/HTTP')
    // The inherited-list notes (the overridden-fields list has its own resets).
    const resets = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid^="web-"] button')).filter(candidate => (candidate.textContent || '').trim() === 'Reset to inherited')
    expect(resets.map(candidate => candidate.getAttribute('aria-label'))).toEqual(['Reset to inherited (source IPs)', 'Reset to inherited (content checks)'])
    for (const reset of resets) expect(reset.classList.contains('runtime-override-reset')).toBe(true)
    const edit = button('Edit inherited filter hosts here')
    expect(edit.classList.contains('runtime-override-reset')).toBe(true)
  })

  it('shows only this layer\'s socket attributes when it replaces the inherited map', () => {
    mount({
      group: checksGroup({ additional_attributes: { 'web_set_sockets_option.SCRIPT_ONLY': '1' } }),
      initial: runtimeDraftFromOverride({ web_runtime: { additional_attributes: { 'web_set_sockets_option.GROUP_ONLY': '2' } }, override_fields: ['web_runtime.additional_attributes'] }),
    })
    clickTab('HTTP transport')
    clickTab('Connection')
    const panel = container.querySelector('.http-socket-compatibility')
    expect(panel?.textContent).toContain('GROUP_ONLY')
    expect(panel?.textContent).not.toContain('SCRIPT_ONLY')
  })
})

describe('RuntimeSettingsGroupEditor SOAP namespaces without a script', () => {
  const SCENARIO_MOUNT: RuntimeEditorGroup = { name: 'Scenario defaults', scriptId: 'defaults' }

  it('adds a namespace key by key so each script keeps its own namespaces', () => {
    mount({ group: SCENARIO_MOUNT, applicableProtocols: ['soap'] })
    clickTab('SOAP')
    expect(container.textContent).not.toContain('No namespaces')
    expect(container.querySelector('[data-testid="soap-namespaces-merge-hint"]')?.textContent).toContain('Each script keeps its own namespaces')
    setInput(container.querySelector('input[aria-label="New namespace prefix"]') as HTMLInputElement, 'xsi')
    setInput(container.querySelector('input[aria-label="New namespace URI"]') as HTMLInputElement, 'urn:xsi')
    click(button('Add namespace'))
    expect(payload()).toEqual({ soap: { namespaces: { xsi: 'urn:xsi' } }, override_fields: ['soap.namespaces.xsi'] })
    click(container.querySelector('button[aria-label="Remove namespace xsi"]')!)
    expect(latest).toBeUndefined()
  })

  it('removes a scenario-default prefix at test level as a listed key with no value', () => {
    mount({
      group: { name: 'Test overrides', scriptId: 'test-overrides' },
      applicableProtocols: ['soap'],
      scenarioDefault: { soap: { namespaces: { ord: 'urn:orders' } }, override_fields: ['soap.namespaces.ord'] } as RuntimeSettingsOverride,
    })
    clickTab('SOAP')
    click(container.querySelector('button[aria-label="Remove namespace ord"]')!)
    expect(latest?.override_fields).toEqual(['soap.namespaces.ord'])
    expect(payload()?.soap?.namespaces?.ord).toBeUndefined()
    expect(container.querySelector('[data-override-path="soap.namespaces.ord"]')?.textContent).toContain('Removed for this layer')
    expect(container.querySelector('button[aria-label="Reset to inherited (namespace ord)"]')?.classList.contains('runtime-override-reset')).toBe(true)
  })

  it('warns that a whole-map row replaces each script\'s namespaces', () => {
    mount({
      group: SCENARIO_MOUNT,
      applicableProtocols: ['soap'],
      initial: runtimeDraftFromOverride({ soap: { namespaces: { xsi: 'urn:xsi' } }, override_fields: ['soap.namespaces'] } as RuntimeSettingsOverride),
    })
    clickTab('SOAP')
    expect(container.querySelector('[data-testid="soap-namespaces-replace-warning"]')).not.toBeNull()
    setInput(container.querySelector('input[aria-label="New namespace prefix"]') as HTMLInputElement, 'ord')
    setInput(container.querySelector('input[aria-label="New namespace URI"]') as HTMLInputElement, 'urn:orders')
    click(button('Add namespace'))
    expect(payload()).toEqual({ soap: { namespaces: { xsi: 'urn:xsi', ord: 'urn:orders' } }, override_fields: ['soap.namespaces'] })
  })
})

describe('RuntimeSettingsGroupEditor inherited values with no single script', () => {
  const ENGINE: ScriptConfig = { base_url: '', http: { keep_alive: true, request_timeout_ms: 60000 } }
  const SCOPE = { group: { name: 'Scenario defaults', scriptId: 'scope' }, engineDefaults: ENGINE, applicableProtocols: ['http', 'soap'] }

  it('says each script decides an inheriting tri-state, select and number on a scope-wide mount', () => {
    mount(SCOPE)
    clickTab('Connection')
    expect(control<HTMLSelectElement>('Keep connections alive', 'select').options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    clickTab('Timeouts')
    expect(control<HTMLInputElement>('Request timeout (ms)', 'input').placeholder).toBe(INHERIT_SCRIPT_VALUE)
    clickTab('SOAP')
    const failOnFault = fieldFor('soap.fault_handling.fail_on_fault').querySelector('select')!
    expect(failOnFault.options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    expect(container.textContent).not.toContain('Inherit (Disabled)')
  })

  it('says each script decides the selects whose inherit text names an option label', () => {
    mount({ ...SCOPE, engineDefaults: { ...ENGINE, soap: { version: '1.1' }, pacing: { type: 'none' } } as ScriptConfig })
    clickTab('SOAP')
    expect(fieldFor('soap.version').querySelector('select')!.options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    clickTab('Iteration Pacing')
    expect(fieldFor('pacing.type').querySelector('select')!.options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    clickTab('Run Logic')
    expect(fieldFor('run_logic.termination_mode').querySelector('select')!.options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    clickTab('Think Time')
    expect(fieldFor('think_time.type').querySelector('select')!.options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    expect(container.textContent).not.toContain('Inherit (SOAP 1.1)')
  })

  it('keeps an HTTP policy field unknown when the scenario row states a different HTTP leaf', () => {
    mount({ ...SCOPE, scenarioDefault: { http: { keep_alive: false }, override_fields: ['http.keep_alive'] } as RuntimeSettingsOverride })
    clickTab('Connection')
    expect(control<HTMLSelectElement>('Per-VUser DNS cache', 'select').options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    expect(control<HTMLSelectElement>('IP family', 'select').options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
  })

  it('keeps the value a scenario row below states, and the script value where a script is known', () => {
    mount({ ...SCOPE, scenarioDefault: { http: { keep_alive: false }, override_fields: ['http.keep_alive'] } as RuntimeSettingsOverride })
    clickTab('Connection')
    expect(control<HTMLSelectElement>('Keep connections alive', 'select').options[0].textContent).toBe('Inherit (Disabled)')
    clickTab('Timeouts')
    expect(control<HTMLInputElement>('Request timeout (ms)', 'input').placeholder).toBe(INHERIT_SCRIPT_VALUE)
    act(() => root.unmount())
    root = createRoot(container)
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', http: { keep_alive: false } } }, engineDefaults: ENGINE })
    clickTab('Connection')
    expect(control<HTMLSelectElement>('Keep connections alive', 'select').options[0].textContent).toBe('Inherit (Disabled)')
  })

  it('treats a group whose script is not loaded like a scope-wide mount', () => {
    mount({ group: { name: 'Checkout', scriptId: 's1', protocol: 'http' }, engineDefaults: ENGINE, scriptLayerUnknown: true })
    clickTab('Connection')
    expect(control<HTMLSelectElement>('Keep connections alive', 'select').options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    expect(badgeText('http.keep_alive')).toBe('Script value')
  })

  it('shows engine values in the Summary as the fallback of each script value', () => {
    mount(SCOPE)
    clickTab('Summary')
    const rows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.runtime-override-summary tbody tr'))
    const transport = rows.find(row => row.cells[0].textContent === 'HTTP transport')!
    expect(transport.cells[1].textContent).toMatch(/^Script value, else /)
    expect(transport.cells[2].textContent).toBe('Script value')
  })

  it('shows an inherited pacing delay in the Inherit format', () => {
    mount({ group: { ...HTTP_GROUP, scriptConfig: { base_url: '', pacing: { type: 'fixed_delay', delay_ms: 2500 } } } })
    clickTab('Iteration Pacing')
    setSelect(control<HTMLSelectElement>('Pacing mode', 'select'), 'fixed_delay')
    expect(fieldFor('pacing.delay_ms').querySelector('input')!.placeholder).toBe('Inherit (2500)')
  })

  it('names the Summary reset the way the field resets are named', () => {
    mount({ group: HTTP_GROUP, initial: runtimeDraftFromOverride({ pacing: { type: 'fixed_delay', delay_ms: 250 }, override_fields: ['pacing'] } as RuntimeSettingsOverride) })
    clickTab('Summary')
    const reset = container.querySelector<HTMLButtonElement>('.runtime-override-summary button')!
    expect(reset.textContent).toBe('Reset to inherited')
    expect(reset.getAttribute('aria-label')).toBe('Reset to inherited (Pacing)')
  })
})

describe('RuntimeSettingsGroupEditor environment variables, redaction rules and protocol mix', () => {
  it('lists each environment variable, redaction rule list and protocol-mix threshold as its own override path', () => {
    mount({ group: { name: 'Checkout', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: 'https://api.test' } } })
    clickTab('Target & identity')
    setInput(container.querySelector('input[aria-label="New Environment variables key"]') as HTMLInputElement, 'REGION')
    setInput(container.querySelector('input[aria-label="New Environment variables value"]') as HTMLInputElement, 'eu')
    click(button('Add entry'))
    expect(payload()).toEqual({ env: { REGION: 'eu' }, override_fields: ['env.REGION'] })

    clickTab('Error handling')
    setInput(container.querySelector('[data-override-path="results.protocol_mix.max_fallback_ratio"] input') as HTMLInputElement, '0.1')
    expect(payload()?.override_fields).toEqual(['env.REGION', 'results.protocol_mix.max_fallback_ratio'])
    expect(payload()?.results).toEqual({ protocol_mix: { max_fallback_ratio: 0.1 } })

    setInput(container.querySelector('input[aria-label="New redaction rule pattern"]') as HTMLInputElement, 'token=[^&]+')
    click(button('Add rule'))
    expect(payload()?.redaction_rules).toEqual([{ pattern: 'token=[^&]+' }])
    expect(payload()?.override_fields).toEqual(['env.REGION', 'results.protocol_mix.max_fallback_ratio', 'redaction_rules'])
  })

  it('offers no protocol mix to a messaging group', () => {
    mount({ group: { name: 'Orders', scriptId: 's2', protocol: 'kafka', scriptConfig: { base_url: '' } } })
    clickTab('Error handling')
    expect(container.querySelector('[data-testid="scenario-protocol-mix-overrides"]')).toBeNull()
  })

  it('edits, inherits, resets, and applies transaction SLAs in the Transaction SLAs panel', () => {
    mount({
      group: {
        name: 'Checkout',
        scriptId: 's1',
        protocol: 'http',
        emittingTransactionNames: ['Login', 'Browse'],
        scriptConfig: {
          base_url: 'https://api.test',
          transaction_sla: {
            default_threshold_ms: 2000,
            transactions: {
              Login: { threshold_ms: 500, required_met_pct: 99 },
            },
          },
        },
      },
    })

    click(container.querySelector('[data-testid="runtime-settings-canonical-group-errors_logging_diagnostics"]')!)
    const loginRow = container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Login"]')!
    expect(loginRow.textContent).toContain('Script value')
    expect(loginRow.textContent).toContain('≤ 500 ms · 99%')

    const targetInput = loginRow.querySelector<HTMLInputElement>('input[aria-label="Override target (s) for Login"]')!
    act(() => {
      targetInput.focus()
      setInput(targetInput, '0.45')
      targetInput.blur()
    })
    expect(payload()).toEqual({
      transaction_sla: { transactions: { Login: { threshold_ms: 450 } } },
      override_fields: ['transaction_sla.transactions.Login'],
    })
    expect(container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Login"]')!.textContent).toContain('≤ 450 ms · 99%')
    expect(container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Login"]')!.textContent).toContain('Group override')

    // Reset removes the path from override_fields and restores script value.
    const resetBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Reset Login SLA override"]')!
    act(() => resetBtn.click())
    expect(payload()?.override_fields ?? []).not.toContain('transaction_sla.transactions.Login')
    expect(container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Login"]')!.textContent).toContain('≤ 500 ms · 99%')

    // Apply-to-groups carries merged transaction_sla forward accurately.
    const sourceRow = runtimeDraftFromOverride({
      override_fields: ['transaction_sla.transactions.Login'],
      transaction_sla: { transactions: { Login: { threshold_ms: 450 } } },
    })
    const { groups: appliedGroups, report } = applyEffectiveRuntimeSettingsToGroupsWithReport(
      [
        { script_id: 's1', runtimeSettings: sourceRow },
        { script_id: 's2', runtimeSettings: undefined },
      ],
      [
        {
          id: 's1',
          name: 'Src',
          protocol: 'http',
          version: '1.0',
          created_at: '',
          script: {
            version: '1.0',
            name: 'Src',
            protocol: 'http',
            config: {
              base_url: '',
              transaction_sla: {
                default_threshold_ms: 2000,
                transactions: { Login: { threshold_ms: 500, required_met_pct: 99 } },
              },
            },
            actions: [],
          },
        },
        { id: 's2', name: 'Dst', protocol: 'http', version: '1.0', created_at: '', script: { version: '1.0', name: 'Dst', protocol: 'http', config: { base_url: '' }, actions: [] } },
      ],
      undefined,
      undefined,
      0,
      [1],
    )
    expect(report.appliedTargets).toEqual([1])
    expect(appliedGroups[1].runtimeSettings?.transaction_sla).toEqual({
      default_threshold_ms: 2000,
      transactions: { Login: { threshold_ms: 450, required_met_pct: 99 } },
    })
  })
})

