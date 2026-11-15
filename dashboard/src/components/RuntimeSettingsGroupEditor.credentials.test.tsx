// @vitest-environment jsdom

import { act, useReducer, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import RuntimeSettingsGroupEditor, { type RuntimeEditorGroup } from './RuntimeSettingsGroupEditor'
import { findInRuntimeGroups, openRuntimeView } from './runtimeTabs/groupEditorTestNavigation'
import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { runtimeDraftFromOverride } from './runtimeSettingsModel'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import { SECRET_REFERENCE_REQUIRED } from './runtime-settings/credentialEntryMode'
import { replaceScenarioRuntimeDefaults, runtimeSettingsFromForm } from './scenarioFormModel'
import { type ScenarioFormState } from '../types/scenarioAuthoring'
import { buildRuntimeSettingsDraft, scenarioDraftReducer, type ScenarioDraftState } from './scenarioDraftUtils'

// Credential controls of the scenario/group override editor: what a field
// held before typing survives the control unmounting while another group is
// open, a cleared or reset stored value can be restored, and credential
// references read as text (on a reference-only mount every credential does).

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

function Harness({ group, initial, scenarioDefault, credentialReferencesOnly }: {
  group: RuntimeEditorGroup
  initial?: ScenarioRuntimeSettingsDraft
  scenarioDefault?: RuntimeSettingsOverride
  credentialReferencesOnly?: boolean
}) {
  const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>(initial)
  return (
    <RuntimeSettingsGroupEditor
      groups={[group]}
      focusedIndex={0}
      onFocusChange={() => {}}
      overrides={[draft]}
      scenarioDefault={scenarioDefault}
      credentialReferencesOnly={credentialReferencesOnly}
      onChange={(_, next) => {
        latest = next
        setDraft(next)
      }}
      onApplyToGroups={() => {}}
    />
  )
}

function mount(props: Parameters<typeof Harness>[0]) {
  act(() => root.render(<Harness {...props} />))
}

const payload = () => (latest ? buildRuntimeSettingsPayload(latest) : undefined)

function control(labelText: string): HTMLInputElement {
  const input = findInRuntimeGroups(container, () => Array.from(container.querySelectorAll('label')).find(candidate =>
    Array.from(candidate.querySelectorAll(':scope > span')).some(span => (span.textContent || '').trim() === labelText),
  )?.querySelector('input'))
  if (!input) throw new Error(`control not found for label: ${labelText}`)
  return input
}

function byAria(label: string): HTMLInputElement {
  const input = findInRuntimeGroups(container, () => container.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`))
  if (!input) throw new Error(`input not found: ${label}`)
  return input
}

function fieldFor(path: string): HTMLElement {
  const found = findInRuntimeGroups(container, () => container.querySelector<HTMLElement>(`.runtime-override-field[data-override-path="${path}"]`))
  if (!found) throw new Error(`override field not found: ${path}`)
  return found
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

function buttonIn(scope: Element, text: string): HTMLButtonElement {
  const found = Array.from(scope.querySelectorAll('button')).find(candidate => (candidate.textContent || '').trim() === text)
  if (!found) throw new Error(`button not found: ${text}`)
  return found as HTMLButtonElement
}

/** Leaves the field's group for the Summary, which unmounts its controls, and comes back. */
function leaveAndReturn(find: () => HTMLInputElement): HTMLInputElement {
  openRuntimeView(container, 'summary')
  return find()
}

const HTTP_GROUP: RuntimeEditorGroup = { name: 'Checkout', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: 'https://script.example.com' } }
const SOAP_GROUP: RuntimeEditorGroup = {
  name: 'Orders',
  scriptId: 's2',
  protocol: 'soap',
  scriptConfig: { base_url: 'https://soap.example.com', soap: { version: '1.1', ws_security: { username_token: { username: 'svc', password_type: 'text' } } } },
}
const KAFKA_GROUP: RuntimeEditorGroup = {
  name: 'Orders stream',
  scriptId: 'k1',
  protocol: 'kafka',
  scriptConfig: { base_url: '', kafka: { brokers: ['k1.example.test:9092'], topic: 'orders', sasl_mechanism: 'plain', sasl_password: 'script-literal' } },
}
const GRPC_GROUP: RuntimeEditorGroup = {
  name: 'Orders RPC',
  scriptId: 'g1',
  protocol: 'grpc',
  scriptConfig: { base_url: '', grpc: { metadata: { 'x-trace': '1' } } },
}

describe('RuntimeSettingsGroupEditor stored credentials across a group switch', () => {
  it('keeps stored HTTP credentials when text typed over them is erased after another group was opened', () => {
    const stored = () => runtimeDraftFromOverride({
      http: {
        auth: { type: 'basic', username: '[REDACTED]', password: '[REDACTED]' },
        proxy: { username: '[REDACTED]', password: '[REDACTED]' },
      } as RuntimeSettingsOverride['http'],
      override_fields: ['http.auth.type', 'http.auth.username', 'http.auth.password', 'http.proxy.username', 'http.proxy.password'],
    })
    mount({ group: HTTP_GROUP, initial: stored() })
    for (const label of ['Authentication password', 'Authentication username', 'Proxy password', 'Proxy username']) {
      setInput(control(label), 'x')
      setInput(leaveAndReturn(() => control(label)), '')
    }
    expect(payload()).toEqual(buildRuntimeSettingsPayload(stored()!))
  })

  it('keeps a stored SOAP username, Kafka secret, secret name and credential map value the same way', () => {
    const soap = () => runtimeDraftFromOverride({
      soap: { ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' } } },
      override_fields: ['soap.ws_security.username_token.username', 'soap.ws_security.username_token.password'],
    } as RuntimeSettingsOverride)
    mount({ group: SOAP_GROUP, initial: soap() })
    for (const label of ['WS-Security username', 'WS-Security password']) {
      setInput(control(label), 'x')
      setInput(leaveAndReturn(() => control(label)), '')
    }
    expect(payload()).toEqual(buildRuntimeSettingsPayload(soap()!))

    act(() => root.unmount())
    root = createRoot(container)
    const kafka = () => runtimeDraftFromOverride({
      kafka: { sasl_password: '[REDACTED]', sasl_password_secret: '[REDACTED]' },
      override_fields: ['kafka.sasl_password', 'kafka.sasl_password_secret'],
    } as RuntimeSettingsOverride)
    mount({ group: KAFKA_GROUP, initial: kafka() })
    for (const label of ['SASL password', 'SASL password secret name']) {
      setInput(control(label), 'x')
      setInput(leaveAndReturn(() => control(label)), '')
    }
    expect(payload()).toEqual(buildRuntimeSettingsPayload(kafka()!))

    act(() => root.unmount())
    root = createRoot(container)
    const grpc = () => runtimeDraftFromOverride({
      grpc: { metadata: { authorization: '[REDACTED]' } },
      override_fields: ['grpc.metadata.authorization'],
    } as RuntimeSettingsOverride)
    mount({ group: GRPC_GROUP, initial: grpc() })
    const auth = 'Default gRPC metadata authorization value'
    setInput(byAria(auth), 'x')
    setInput(leaveAndReturn(() => byAria(auth)), '')
    expect(payload()).toEqual(buildRuntimeSettingsPayload(grpc()!))
  })

  it('returns an inheriting field to inherited when typed text is erased after another group was opened', () => {
    mount({ group: HTTP_GROUP, initial: runtimeDraftFromOverride({ log: { level: 'debug' }, override_fields: ['log.level'] } as RuntimeSettingsOverride) })
    setInput(control('Proxy password'), 'x')
    expect(payload()?.override_fields).toContain('http.proxy.password')
    setInput(leaveAndReturn(() => control('Proxy password')), '')
    expect(payload()).toEqual({ log: { level: 'debug' }, override_fields: ['log.level'] })
  })

  it('forgets what was typed when another row is swapped in', () => {
    const storedRow = runtimeDraftFromOverride({ http: { proxy: { password: '[REDACTED]' } }, override_fields: ['http.proxy.password'] } as RuntimeSettingsOverride)
    function Swapper() {
      const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>(storedRow)
      return (
        <>
          <button type="button" data-testid="swap" onClick={() => setDraft(runtimeDraftFromOverride({ http: { proxy: { password: 'x' } }, log: { level: 'debug' }, override_fields: ['http.proxy.password', 'log.level'] } as RuntimeSettingsOverride))}>swap</button>
          <RuntimeSettingsGroupEditor groups={[HTTP_GROUP]} focusedIndex={0} onFocusChange={() => {}} overrides={[draft]}
            onChange={(_, next) => { latest = next; setDraft(next) }} onApplyToGroups={() => {}} />
        </>
      )
    }
    act(() => root.render(<Swapper />))
    setInput(control('Proxy password'), 'x')
    // A row the editor did not emit holds the same text: erasing it is not
    // erasing what was typed over the stored secret.
    click(container.querySelector('[data-testid="swap"]')!)
    setInput(control('Proxy password'), '')
    expect(payload()?.override_fields ?? []).not.toContain('http.proxy.password')
  })
})

// Hosts that hand the editor a new row object on every render: the scenario
// defaults mount (the form keeps the override and rebuilds the draft) and the
// test overrides mount (the reducer deep-clones the draft it is given).
function RebuildingHost({ group, initial, rebuild, scope }: {
  group: RuntimeEditorGroup
  initial: RuntimeSettingsOverride
  rebuild: 'form' | 'clone'
  scope?: boolean
}) {
  const [form, setForm] = useState<ScenarioFormState>(() => ({ runtime_settings: initial } as unknown as ScenarioFormState))
  const [cloneState, dispatch] = useReducer(scenarioDraftReducer, undefined, () => ({ runtimeSettings: buildRuntimeSettingsDraft(initial) } as ScenarioDraftState))
  return (
    <RuntimeSettingsGroupEditor
      groups={[scope ? { name: 'Scenario defaults', scriptId: 'scn' } : group]}
      focusedIndex={0}
      onFocusChange={() => {}}
      hideApplyPanel
      applicableProtocols={scope ? [group.protocol ?? 'http'] : undefined}
      overrides={[rebuild === 'form' ? runtimeSettingsFromForm(form) : cloneState.runtimeSettings]}
      onChange={(_, next) => {
        latest = next
        if (rebuild === 'form') setForm(prev => replaceScenarioRuntimeDefaults(prev, next))
        else dispatch({ type: 'replaceRuntimeSettings', value: next ?? { log_level: '', auto_transactions: '' } })
      }}
      onApplyToGroups={() => {}}
    />
  )
}

describe('RuntimeSettingsGroupEditor stored credentials on hosts that rebuild the row', () => {
  const storedProxy = {
    http: { proxy: { username: '[REDACTED]', password: '[REDACTED]' } },
    override_fields: ['http.proxy.username', 'http.proxy.password'],
  } as RuntimeSettingsOverride

  for (const rebuild of ['form', 'clone'] as const) {
    it(`keeps a stored secret when typed text is erased, in place or after another group was opened (${rebuild})`, () => {
      act(() => root.render(<RebuildingHost group={HTTP_GROUP} initial={storedProxy} rebuild={rebuild} scope={rebuild === 'form'} />))
      for (const label of ['Proxy password', 'Proxy username']) {
        setInput(control(label), 'x')
        setInput(control(label), '')
        expect(payload()).toEqual(buildRuntimeSettingsPayload(runtimeDraftFromOverride(storedProxy)!))
        setInput(control(label), 'x')
        setInput(leaveAndReturn(() => control(label)), '')
        expect(payload()).toEqual(buildRuntimeSettingsPayload(runtimeDraftFromOverride(storedProxy)!))
      }
    })

    it(`restores a cleared stored secret and masked username (${rebuild})`, () => {
      act(() => root.render(<RebuildingHost group={HTTP_GROUP} initial={storedProxy} rebuild={rebuild} scope={rebuild === 'form'} />))
      click(buttonIn(fieldFor('http.proxy.password'), 'Clear stored secret'))
      expect(payload()?.http?.proxy?.password).toBe('')
      click(buttonIn(fieldFor('http.proxy.password'), 'Restore stored secret'))
      click(buttonIn(fieldFor('http.proxy.username'), 'Clear stored value'))
      click(buttonIn(fieldFor('http.proxy.username'), 'Restore stored value'))
      expect(payload()).toEqual(buildRuntimeSettingsPayload(runtimeDraftFromOverride(storedProxy)!))
    })
  }

  it('keeps an owned masked credential map value and an explicit clear the same way', () => {
    const grpc = { grpc: { metadata: { authorization: '[REDACTED]' } }, override_fields: ['grpc.metadata.authorization'] } as RuntimeSettingsOverride
    act(() => root.render(<RebuildingHost group={GRPC_GROUP} initial={grpc} rebuild="clone" />))
    const auth = 'Default gRPC metadata authorization value'
    setInput(byAria(auth), 'x')
    setInput(byAria(auth), '')
    expect(payload()).toEqual(buildRuntimeSettingsPayload(runtimeDraftFromOverride(grpc)!))

    act(() => root.unmount())
    root = createRoot(container)
    const cleared = { http: { user_agent: '' }, override_fields: ['http.user_agent'] } as RuntimeSettingsOverride
    act(() => root.render(<RebuildingHost group={HTTP_GROUP} initial={cleared} rebuild="form" scope />))
    const userAgent = () => fieldFor('http.user_agent').querySelector('input')!
    setInput(userAgent(), 'x')
    setInput(userAgent(), '')
    expect(payload()?.override_fields).toContain('http.user_agent')
    expect(payload()?.http?.user_agent).toBe('')
  })
})

describe('RuntimeSettingsGroupEditor stored credential actions', () => {
  const stored = () => runtimeDraftFromOverride({
    http: { proxy: { username: '[REDACTED]', password: '[REDACTED]' } } as RuntimeSettingsOverride['http'],
    override_fields: ['http.proxy.username', 'http.proxy.password'],
  })

  it('restores a stored secret after Clear and after Reset to inherited, and says what each action does', () => {
    mount({ group: HTTP_GROUP, initial: stored() })
    const field = () => fieldFor('http.proxy.password')
    expect(field().querySelector('.runtime-override-stored-hint')?.textContent).toContain('Clear runs with no value')
    click(buttonIn(field(), 'Clear stored secret'))
    expect(payload()?.http?.proxy?.password).toBe('')
    click(buttonIn(field(), 'Restore stored secret'))
    expect(payload()).toEqual(buildRuntimeSettingsPayload(stored()!))
    expect(field().querySelector('.runtime-override-secret-restore')).toBeNull()

    click(field().querySelector('.runtime-override-reset')!)
    expect(payload()?.override_fields).not.toContain('http.proxy.password')
    // The restore survives the control unmounting while another group is open.
    openRuntimeView(container, 'summary')
    click(buttonIn(field(), 'Restore stored secret'))
    expect(payload()).toEqual(buildRuntimeSettingsPayload(stored()!))
  })

  it('clears a masked stored username to run with no value, and restores it', () => {
    mount({ group: HTTP_GROUP, initial: stored() })
    const field = () => fieldFor('http.proxy.username')
    click(buttonIn(field(), 'Clear stored value'))
    expect(payload()?.http?.proxy?.username).toBe('')
    expect(payload()?.override_fields).toContain('http.proxy.username')
    click(buttonIn(field(), 'Restore stored value'))
    expect(payload()).toEqual(buildRuntimeSettingsPayload(stored()!))
  })

  it('clears and restores a masked stored WS-Security username', () => {
    const soap = () => runtimeDraftFromOverride({
      soap: { ws_security: { username_token: { username: '[REDACTED]' } } },
      override_fields: ['soap.ws_security.username_token.username'],
    } as RuntimeSettingsOverride)
    mount({ group: SOAP_GROUP, initial: soap() })
    const field = () => fieldFor('soap.ws_security.username_token.username')
    expect(control('WS-Security username').placeholder).toBe('Stored username (unchanged)')
    click(buttonIn(field(), 'Clear stored value'))
    expect(payload()?.soap?.ws_security?.username_token?.username).toBe('')
    expect(payload()?.override_fields).toContain('soap.ws_security.username_token.username')
    click(buttonIn(field(), 'Restore stored value'))
    expect(payload()).toEqual(buildRuntimeSettingsPayload(soap()!))
  })

  it('on a reference-only mount offers no way to keep or restore a stored value', () => {
    mount({ group: HTTP_GROUP, initial: stored(), credentialReferencesOnly: true })
    const field = () => fieldFor('http.proxy.password')
    expect(field().textContent).not.toContain('erasing what you typed keeps it')
    expect(field().querySelector('.runtime-override-stored-hint')?.textContent).toContain('{{secret.NAME}}')
    click(buttonIn(field(), 'Clear stored secret'))
    expect(field().querySelector('.runtime-override-secret-restore')).toBeNull()
    click(field().querySelector('.runtime-override-reset')!)
    expect(field().querySelector('.runtime-override-secret-restore')).toBeNull()
  })

  it('offers no restore for a field that never held a stored value', () => {
    mount({ group: HTTP_GROUP })
    setInput(control('Proxy password'), 'typed')
    setInput(control('Proxy password'), '')
    expect(fieldFor('http.proxy.password').querySelector('.runtime-override-secret-restore')).toBeNull()
  })
})

describe('RuntimeSettingsGroupEditor credential references', () => {
  it('shows a {{secret.NAME}} reference as text and keeps a typed credential hidden', () => {
    mount({
      group: KAFKA_GROUP,
      initial: runtimeDraftFromOverride({ kafka: { sasl_password: '{{secret.KAFKA_PW}}' }, override_fields: ['kafka.sasl_password'] } as RuntimeSettingsOverride),
    })
    const password = control('SASL password')
    expect(password.type).toBe('text')
    expect(password.value).toBe('{{secret.KAFKA_PW}}')
    setInput(password, 'hunter2')
    expect(control('SASL password').type).toBe('password')

    act(() => root.unmount())
    root = createRoot(container)
    mount({
      group: GRPC_GROUP,
      initial: runtimeDraftFromOverride({ grpc: { metadata: { authorization: '{{secret.GRPC_TOKEN}}' } }, override_fields: ['grpc.metadata.authorization'] } as RuntimeSettingsOverride),
    })
    const auth = byAria('Default gRPC metadata authorization value')
    expect(auth.type).toBe('text')
    expect(auth.value).toBe('{{secret.GRPC_TOKEN}}')
    setInput(auth, 'Bearer literal')
    expect(byAria('Default gRPC metadata authorization value').type).toBe('password')
  })

  it('on a reference-only mount shows credentials as text with a reference placeholder and flags a typed value', () => {
    mount({ group: HTTP_GROUP, credentialReferencesOnly: true })
    const password = control('Authentication password')
    expect(password.type).toBe('text')
    expect(password.placeholder).toBe('{{secret.NAME}}')
    setInput(password, 'hunter2')
    expect(fieldFor('http.auth.password').querySelector('[role="alert"]')?.textContent).toBe(SECRET_REFERENCE_REQUIRED)
    setInput(control('Authentication password'), '{{secret.API_PASSWORD}}')
    expect(fieldFor('http.auth.password').querySelector('[role="alert"]')).toBeNull()
    expect(fieldFor('http.auth.password').textContent).toContain('Uses project secret API_PASSWORD')
  })
})

describe('RuntimeSettingsGroupEditor environment variables summary', () => {
  it('names the environment variables the layers set, never their values, and resets this layer’s', () => {
    mount({
      group: HTTP_GROUP,
      scenarioDefault: { env: { REGION: 'east' } },
      initial: runtimeDraftFromOverride({ env: { API_TOKEN: '[REDACTED]' }, pacing: { type: 'fixed_delay', delay_ms: 5 }, override_fields: ['env.API_TOKEN', 'pacing'] } as RuntimeSettingsOverride),
    })
    const row = () => container.querySelector('[data-testid="runtime-summary-row-env"]')
    expect(row()?.textContent).toContain('API_TOKEN, REGION')
    expect(row()?.textContent).not.toContain('REDACTED')
    expect(row()?.textContent).not.toContain('east')
    click(row()!.querySelector('.runtime-override-reset')!)
    expect(payload()?.override_fields).toEqual(['pacing'])
    expect(row()?.textContent).toContain('REGION')
    expect(row()?.querySelector('.runtime-override-reset')).toBeNull()
  })
})
