// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import RuntimeSettingsGroupEditor, { type RuntimeEditorGroup } from './RuntimeSettingsGroupEditor'
import { openRuntimeView, shownRuntimeView } from './runtimeTabs/groupEditorTestNavigation'
import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../types'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import { runtimeDraftFromOverride } from './runtimeSettingsModel'

// The scenario environment variables and redaction rules: edited on the
// scenario-defaults, group, create-test and plan mounts, key by key for env
// (env.NAME) and as one list for redaction_rules.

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

const HTTP_GROUP: RuntimeEditorGroup = { name: 'Checkout', scriptId: 's1', protocol: 'http', scriptConfig: { base_url: 'https://shop.example.test' } }

interface HarnessProps { scenarioDefault?: RuntimeSettingsOverride; editsEnvAndRedaction?: boolean; credentialReferencesOnly?: boolean; initial?: ScenarioRuntimeSettingsDraft; focusRequest?: { paths: readonly string[] } }

function Harness({ scenarioDefault, editsEnvAndRedaction, credentialReferencesOnly, initial, focusRequest }: HarnessProps) {
  const [draft, setDraft] = useState<ScenarioRuntimeSettingsDraft | undefined>(initial)
  return (
    <RuntimeSettingsGroupEditor
      groups={[HTTP_GROUP]}
      focusedIndex={0}
      onFocusChange={() => {}}
      scenarioDefault={scenarioDefault}
      overrides={[draft]}
      editsEnvAndRedaction={editsEnvAndRedaction}
      credentialReferencesOnly={credentialReferencesOnly}
      focusRequest={focusRequest}
      onChange={(_, next) => {
        latest = next
        setDraft(next)
      }}
      onApplyToGroups={() => {}}
    />
  )
}

function mount(props: HarnessProps = {}) {
  act(() => root.render(<Harness {...props} />))
}

const payload = () => (latest ? buildRuntimeSettingsPayload(latest) : undefined)
const input = (label: string) => container.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`)!
const button = (text: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent === text || candidate.getAttribute('aria-label') === text)!

function type(element: HTMLInputElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

describe('scenario environment variables', () => {
  it('adds an environment variable as its own env.NAME override', () => {
    mount()
    openRuntimeView(container, 'target_identity')
    type(input('New Environment variables key'), 'FOO')
    type(input('New Environment variables value'), 'bar')
    act(() => button('Add entry').click())
    expect(payload()).toEqual({ env: { FOO: 'bar' }, override_fields: ['env.FOO'] })
    expect(container.querySelector('[data-override-path="env"] .runtime-field-provenance')?.textContent).toBe('Group override')
  })

  it('keeps names that differ only in letter case apart', () => {
    mount({ scenarioDefault: { env: { Region: 'west' }, override_fields: ['env.Region'] } as RuntimeSettingsOverride })
    openRuntimeView(container, 'target_identity')
    expect(input('Environment variables Region value').value).toBe('west')
    type(input('New Environment variables key'), 'REGION')
    type(input('New Environment variables value'), 'east')
    act(() => button('Add entry').click())
    expect(payload()).toEqual({ env: { REGION: 'east' }, override_fields: ['env.REGION'] })
  })

  it('adds an environment variable as its own override path and keeps case-variant names apart', () => {
    mount({ scenarioDefault: { env: { region: 'us' }, override_fields: ['env.region'] } as RuntimeSettingsOverride })
    openRuntimeView(container, 'target_identity')
    const editor = container.querySelector('[data-testid="scenario-env-overrides"]')!
    type(editor.querySelector<HTMLInputElement>('input[aria-label="New Environment variables key"]')!, 'REGION')
    type(editor.querySelector<HTMLInputElement>('input[aria-label="New Environment variables value"]')!, 'eu')
    const add = Array.from(editor.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent === 'Add entry')!
    expect(add.disabled).toBe(false)
    act(() => add.click())
    expect(payload()?.override_fields).toEqual(['env.REGION'])
    expect(payload()?.env).toEqual({ REGION: 'eu' })
  })

  it('takes a credential-named variable as a visible {{secret.NAME}} reference on a plan entry', () => {
    mount({ credentialReferencesOnly: true })
    openRuntimeView(container, 'target_identity')
    type(input('New Environment variables key'), 'API_TOKEN')
    const value = input('New Environment variables value')
    expect(value.type).toBe('text')
    expect(value.placeholder).toBe('{{secret.NAME}}')
  })

  it('types a credential-named variable hidden', () => {
    mount({ scenarioDefault: { env: { API_TOKEN: '[REDACTED]' }, override_fields: ['env.API_TOKEN'] } as RuntimeSettingsOverride })
    openRuntimeView(container, 'target_identity')
    expect(input('Environment variables API_TOKEN value').type).toBe('password')
  })
})

describe('scenario redaction rules', () => {
  it('adds a rule as the whole redaction_rules list, and removing the last one returns to inherited', () => {
    mount()
    openRuntimeView(container, 'errors_logging_diagnostics')
    expect(button('Add rule').disabled).toBe(true)
    type(input('New redaction rule name'), 'Session token')
    type(input('New redaction rule pattern'), 'token=[^&]+')
    act(() => button('Add rule').click())
    expect(payload()).toEqual({ redaction_rules: [{ name: 'Session token', pattern: 'token=[^&]+' }], override_fields: ['redaction_rules'] })
    type(input('Redaction rule 1 replacement'), 'token=***')
    expect(payload()?.redaction_rules).toEqual([{ name: 'Session token', pattern: 'token=[^&]+', replacement: 'token=***' }])
    type(input('Redaction rule 1 pattern'), '')
    expect(container.querySelector('[data-testid="redaction-rule-row"] [role="alert"]')?.textContent).toBe('Enter a pattern.')
    act(() => button('Remove redaction rule 1').click())
    expect(payload()).toBeUndefined()
  })

  it('keeps a rule with an empty pattern in the editor but out of the written list', () => {
    mount()
    openRuntimeView(container, 'errors_logging_diagnostics')
    type(input('New redaction rule pattern'), 'token=[^&]+')
    act(() => button('Add rule').click())
    type(input('New redaction rule pattern'), 'sid=\\w+')
    act(() => button('Add rule').click())
    expect(payload()?.redaction_rules).toEqual([{ pattern: 'token=[^&]+' }, { pattern: 'sid=\\w+' }])
    type(input('Redaction rule 1 pattern'), '')
    expect(container.querySelectorAll('[data-testid="redaction-rule-row"]')).toHaveLength(2)
    expect(input('Redaction rule 1 pattern').value).toBe('')
    expect(container.querySelector('[data-testid="redaction-rule-row"] [role="alert"]')?.textContent).toBe('Enter a pattern.')
    expect(payload()?.redaction_rules).toEqual([{ pattern: 'sid=\\w+' }])
    type(input('Redaction rule 1 pattern'), 'session=[^&]+')
    expect(payload()?.redaction_rules).toEqual([{ pattern: 'session=[^&]+' }, { pattern: 'sid=\\w+' }])
  })

  it('shows the scenario rules as inherited and clears them with an explicit empty list', () => {
    mount({ scenarioDefault: { redaction_rules: [{ pattern: 'secret=\\w+' }], override_fields: ['redaction_rules'] } as RuntimeSettingsOverride })
    openRuntimeView(container, 'errors_logging_diagnostics')
    expect(input('Redaction rule 1 pattern').value).toBe('secret=\\w+')
    expect(container.querySelector('[data-override-path="redaction_rules"] .runtime-field-provenance')?.textContent).toBe('Scenario default')
    act(() => button('Remove redaction rule 1').click())
    // The path listed with no rules clears the scenario's list for this layer.
    expect(payload()).toEqual({ override_fields: ['redaction_rules'] })
    expect(container.querySelector('[data-testid="redaction-rules-editor"]')?.textContent).toContain('No rules (overrides inherited).')
  })

  it('keeps a group\'s unwritten rule out of another group that inherits the same rules', () => {
    const PAY_GROUP: RuntimeEditorGroup = { name: 'Payments', scriptId: 's2', protocol: 'http', scriptConfig: { base_url: 'https://pay.example.test' } }
    const written: Array<ScenarioRuntimeSettingsDraft | undefined> = []
    function TwoGroups() {
      const [rows, setRows] = useState<Array<ScenarioRuntimeSettingsDraft | undefined>>([undefined, undefined])
      const [focused, setFocused] = useState(0)
      return (
        <RuntimeSettingsGroupEditor
          groups={[HTTP_GROUP, PAY_GROUP]}
          focusedIndex={focused}
          onFocusChange={setFocused}
          scenarioDefault={{ redaction_rules: [{ pattern: 'secret=\\w+' }], override_fields: ['redaction_rules'] } as RuntimeSettingsOverride}
          overrides={rows}
          onChange={(at, next) => {
            written[at] = next
            setRows(previous => previous.map((row, position) => (position === at ? next : row)))
          }}
          onApplyToGroups={() => {}}
        />
      )
    }
    act(() => root.render(<TwoGroups />))
    openRuntimeView(container, 'errors_logging_diagnostics')
    type(input('New redaction rule pattern'), 'token=[^&]+')
    act(() => button('Add rule').click())
    type(input('Redaction rule 2 pattern'), '')
    expect(container.querySelectorAll('[data-testid="redaction-rule-row"]')).toHaveLength(2)
    const picker = container.querySelector<HTMLSelectElement>('select[aria-label="Script group"]')!
    act(() => {
      picker.value = '1'
      picker.dispatchEvent(new Event('change', { bubbles: true }))
    })
    openRuntimeView(container, 'errors_logging_diagnostics')
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Script group"]')!.value).toBe('1')
    expect(container.querySelectorAll('[data-testid="redaction-rule-row"]')).toHaveLength(1)
    type(input('Redaction rule 1 name'), 'Session')
    expect(written[1] ? buildRuntimeSettingsPayload(written[1])?.redaction_rules : undefined).toEqual([{ name: 'Session', pattern: 'secret=\\w+' }])
  })
})

describe('scenario redaction rules typed on a layer', () => {
  it('adds a rule as the layer list, and removing the last rule of the layer list returns to inherited', () => {
    mount()
    openRuntimeView(container, 'errors_logging_diagnostics')
    expect(button('Add rule').disabled).toBe(true)
    // RE2 syntax is checked by the server (a browser expression accepts and
    // refuses different patterns), so an incomplete pattern is not refused here.
    type(input('New redaction rule pattern'), 'token=[^&]+')
    type(input('New redaction rule replacement'), 'token=***')
    act(() => button('Add rule').click())
    expect(payload()?.redaction_rules).toEqual([{ pattern: 'token=[^&]+', replacement: 'token=***' }])
    act(() => button('Remove redaction rule 1').click())
    expect(payload()).toBeUndefined()
  })
})

describe('mounts whose save cannot carry env or redaction rules', () => {
  it('offers neither editor', () => {
    mount({ editsEnvAndRedaction: false })
    openRuntimeView(container, 'target_identity')
    expect(container.querySelector('[data-override-path="env"]')).toBeNull()
    openRuntimeView(container, 'errors_logging_diagnostics')
    expect(container.querySelector('[data-testid="redaction-rules-editor"]')).toBeNull()
  })

  it('shows no environment variable or redaction rule editor for a host that cannot save them', () => {
    mount({ editsEnvAndRedaction: false })
    openRuntimeView(container, 'target_identity')
    expect(container.querySelector('[data-testid="scenario-env-overrides"]')).toBeNull()
    openRuntimeView(container, 'errors_logging_diagnostics')
    expect(container.querySelector('[aria-label="Redaction rules"]')).toBeNull()
  })
})

describe('reset all to inherited', () => {
  const ROW = { base_url: 'https://group.example.test', env: { FOO: 'bar' }, redaction_rules: [{ pattern: 'token=[^&]+' }], override_fields: ['base_url', 'env.FOO', 'redaction_rules'] } as RuntimeSettingsOverride
  const confirm = () => container.querySelector('[data-testid="runtime-reset-all-confirm"]')
  const listed = () => Array.from(confirm()?.querySelectorAll('[data-testid="runtime-reset-all-paths"] li') ?? []).map(item => item.textContent)

  it('clears the environment variables and redaction rules too, and lists every override it clears', () => {
    mount({ initial: runtimeDraftFromOverride(ROW) })
    act(() => button('Reset all to inherited').click())
    expect(confirm()?.textContent).toContain('Reset 3 overrides')
    expect(listed()).toEqual(['Base URL', 'Environment variable FOO', 'Redaction rules'])
    expect(confirm()?.textContent).not.toContain('are kept')
    act(() => button('Reset all').click())
    expect(latest).toBeUndefined()
  })

  it('keeps them on a host that cannot save them, and says so', () => {
    mount({ initial: runtimeDraftFromOverride(ROW), editsEnvAndRedaction: false })
    act(() => button('Reset all to inherited').click())
    expect(confirm()?.textContent).toContain('Reset 1 override')
    expect(listed()).toEqual(['Base URL'])
    expect(confirm()?.textContent).toContain('Environment variables and redaction rules are kept.')
    act(() => button('Reset all').click())
    expect(payload()).toEqual({ env: { FOO: 'bar' }, redaction_rules: [{ pattern: 'token=[^&]+' }], override_fields: ['env.FOO', 'redaction_rules'] })
  })
})

describe('environment variables and redaction rules on the rail and in the summary', () => {
  const ROW = { env: { REGION: 'west' }, redaction_rules: [{ pattern: 'token=[^&]+' }], override_fields: ['env.REGION', 'redaction_rules'] } as RuntimeSettingsOverride
  const pillOverrides = (id: string) => container.querySelector(`[data-testid="runtime-settings-canonical-group-overrides-${id}"]`)?.textContent ?? ''
  const search = (text: string) => {
    const field = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    type(field, text)
    return Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button[data-canonical-group]')).map(pill => pill.getAttribute('data-canonical-group'))
  }

  it('counts them on the pills of the groups that edit them and finds them in search', () => {
    mount({ initial: runtimeDraftFromOverride(ROW) })
    expect(pillOverrides('target_identity')).toContain('1')
    expect(pillOverrides('errors_logging_diagnostics')).toContain('1')
    expect(search('Environment variables')).toEqual(['target_identity'])
    expect(search('Redaction rules')).toEqual(['errors_logging_diagnostics'])
  })

  it('lists redaction rules in the summary with a reset', () => {
    mount({ initial: runtimeDraftFromOverride(ROW) })
    openRuntimeView(container, 'summary')
    const row = container.querySelector('[data-testid="runtime-summary-row-redaction_rules"]')
    expect(row?.textContent).toContain('1 rule')
    act(() => (row!.querySelector('button') as HTMLButtonElement).click())
    expect(payload()).toEqual({ env: { REGION: 'west' }, override_fields: ['env.REGION'] })
  })

  it('offers no reset and says where to edit them on a host that cannot save them', () => {
    mount({ initial: runtimeDraftFromOverride(ROW), editsEnvAndRedaction: false })
    openRuntimeView(container, 'summary')
    for (const testId of ['runtime-summary-row-env', 'runtime-summary-row-redaction_rules']) {
      const row = container.querySelector(`[data-testid="${testId}"]`)
      expect(row?.querySelector('button')).toBeNull()
      expect(row?.textContent).toContain('Edit in the scenario editor')
    }
    expect(search('Environment variables')).toEqual([])
  })

  it('opens the group that edits a refused environment variable or the redaction rules on a plan entry focus request', () => {
    const initial = runtimeDraftFromOverride({ env: { API_TOKEN: 'abc123' }, redaction_rules: [{ pattern: 'x' }], override_fields: ['env.API_TOKEN', 'redaction_rules'] } as RuntimeSettingsOverride)
    mount({ credentialReferencesOnly: true, initial })
    openRuntimeView(container, 'summary')
    mount({ credentialReferencesOnly: true, initial, focusRequest: { paths: ['env.API_TOKEN'] } })
    expect(shownRuntimeView(container)).toBe('target_identity')
    mount({ credentialReferencesOnly: true, initial, focusRequest: { paths: ['redaction_rules'] } })
    expect(shownRuntimeView(container)).toBe('errors_logging_diagnostics')
  })

  it('flags a typed credential-named variable on a plan entry and says the reference rule', () => {
    mount({ credentialReferencesOnly: true, initial: runtimeDraftFromOverride({ env: { API_TOKEN: 'abc123' }, override_fields: ['env.API_TOKEN'] } as RuntimeSettingsOverride) })
    openRuntimeView(container, 'target_identity')
    const editor = container.querySelector('[data-testid="scenario-env-overrides"]')!
    expect(editor.textContent).toContain('{{secret.NAME}} reference')
    expect(editor.textContent).not.toContain('stored as a project secret')
    expect(editor.querySelector('[role="alert"]')?.textContent).toContain('{{secret.NAME}} reference')
    type(input('Environment variables API_TOKEN value'), '{{secret.API_TOKEN}}')
    expect(editor.querySelector('[role="alert"]')).toBeNull()
  })
})

// A stored v1 row (no override_fields) or a partial row listing `env` whole
// overlays its own names on the scenario's. Editing one name splits the whole
// env into one path per name first, so Remove removes that name alone.
describe('environment variables on a row that lists env whole', () => {
  const SCENARIO_ENV = { env: { A: 'y', B: 'z' }, override_fields: ['env.A', 'env.B'] } as RuntimeSettingsOverride
  const valueInput = (key: string) => container.querySelector<HTMLInputElement>(`input[aria-label="Environment variables ${key} value"]`)
  const removeButton = (key: string) => container.querySelector<HTMLButtonElement>(`button[aria-label="Remove Environment variables ${key}"]`)!

  function mountWhole(row: RuntimeSettingsOverride, scenarioDefault: RuntimeSettingsOverride = SCENARIO_ENV) {
    mount({ scenarioDefault, initial: runtimeDraftFromOverride(row) })
    openRuntimeView(container, 'target_identity')
  }

  it('removes the only own name for this layer and keeps the inherited ones', () => {
    mountWhole({ env: { A: 'x' } } as RuntimeSettingsOverride)
    expect(valueInput('A')?.value).toBe('x')
    expect(valueInput('B')?.value).toBe('z')
    act(() => removeButton('A').click())
    expect(valueInput('B')?.value).toBe('z')
    // A removed name runs empty for this layer.
    expect(valueInput('A')?.value).toBe('')
    expect(payload()).toEqual({ env: { A: '' }, override_fields: ['env.A'] })
  })

  it('removes one of several own names instead of returning it to the inherited value', () => {
    mountWhole({ env: { A: 'x', C: 'w' } } as RuntimeSettingsOverride)
    act(() => removeButton('A').click())
    expect(valueInput('A')?.value).toBe('')
    expect(valueInput('C')?.value).toBe('w')
    expect(payload()).toEqual({ env: { A: '', C: 'w' }, override_fields: ['env.A', 'env.C'] })
  })

  it('removes a name only the scenario sets', () => {
    mountWhole({ env: { A: 'x' } } as RuntimeSettingsOverride)
    act(() => removeButton('B').click())
    expect(valueInput('B')?.value).toBe('')
    expect(valueInput('A')?.value).toBe('x')
    expect(payload()).toEqual({ env: { A: 'x', B: '' }, override_fields: ['env.A', 'env.B'] })
  })

  it('offers no Reset for an inherited name the row does not carry', () => {
    mountWhole({ env: { A: 'x' } } as RuntimeSettingsOverride)
    expect(container.querySelector('button[aria-label="Reset to inherited (Environment variables A)"]')).not.toBeNull()
    expect(container.querySelector('button[aria-label="Reset to inherited (Environment variables B)"]')).toBeNull()
  })

  it('returns an inherited masked value to inheriting when typing over it is erased', () => {
    mountWhole({ env: { A: 'x' } } as RuntimeSettingsOverride, { env: { A: 'y', API_TOKEN: '[REDACTED]' }, override_fields: ['env.A', 'env.API_TOKEN'] } as RuntimeSettingsOverride)
    type(valueInput('API_TOKEN')!, 'q')
    type(valueInput('API_TOKEN')!, '')
    expect(payload()).toEqual({ env: { A: 'x' }, override_fields: ['env.A'] })
  })

  it('keeps the inherited names cleared when a name is added to an env that clears them', () => {
    mountWhole({ env: {}, override_fields: ['env'] } as RuntimeSettingsOverride)
    type(input('New Environment variables key'), 'C')
    type(input('New Environment variables value'), 'v')
    act(() => button('Add entry (Environment variables)').click())
    const out = payload()
    expect(out?.env).toEqual({ A: '', B: '', C: 'v' })
    expect([...(out?.override_fields ?? [])].sort()).toEqual(['env.A', 'env.B', 'env.C'])
    expect(valueInput('A')?.value).toBe('')
    expect(valueInput('B')?.value).toBe('')
    expect(valueInput('C')?.value).toBe('v')
  })
})
