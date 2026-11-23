// @vitest-environment jsdom

import { act, useState, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import MapOverrideEditor from '../runtimeTabs/MapOverrideEditor'
import SecretNameOverrideInput from '../runtimeTabs/SecretNameOverrideInput'
import WebHttpTab from '../runtimeTabs/WebHttpTab'
import {
  ClearableTextOverrideInput,
  MaskedTextOverrideInput,
  RuntimeOverrideField,
  RuntimeOverridePanelList,
  SecretOverrideInput,
  TriStateOverrideSelect,
} from './ScenarioOverrideFields'
import { formatOverrideEntryValue, formatOverrideValue, REDACTED_SECRET } from './scenarioOverrideValues'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

function render(node: ReactNode) {
  act(() => root.render(node))
}

function change(element: HTMLInputElement | HTMLSelectElement, value: string) {
  const prototype = element instanceof HTMLSelectElement ? window.HTMLSelectElement.prototype : window.HTMLInputElement.prototype
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')!.set!
  act(() => {
    setter.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

describe('TriStateOverrideSelect', () => {
  it('labels Inherit with the inherited value and reports undefined, true or false', () => {
    const onChange = vi.fn()
    render(<TriStateOverrideSelect label="Keep-alive" value={undefined} inheritedValue onChange={onChange} />)
    const select = container.querySelector('select') as HTMLSelectElement
    expect(Array.from(select.options).map(option => option.textContent)).toEqual(['Inherit (Enabled)', 'Enabled', 'Disabled'])
    expect(select.value).toBe('')
    change(select, 'false')
    change(select, 'true')
    change(select, '')
    expect(onChange.mock.calls.map(call => call[0])).toEqual([false, true, undefined])
  })

  it('shows an explicit false override apart from inheriting false', () => {
    render(<TriStateOverrideSelect label="Skip TLS verification" value={false} inheritedValue={false} onChange={() => {}} />)
    expect((container.querySelector('select') as HTMLSelectElement).value).toBe('false')
  })
})

describe('SecretOverrideInput', () => {
  it('keeps a stored secret masked, replaces it when typed and clears it with an empty value', () => {
    const onChange = vi.fn()
    render(<SecretOverrideInput label="WS-Security password" value={REDACTED_SECRET} inheritsValue={false} onChange={onChange} />)
    const input = container.querySelector('input') as HTMLInputElement
    expect(input.type).toBe('password')
    expect(input.value).toBe('')
    expect(input.placeholder).toBe('Stored secret (unchanged)')
    change(input, 'typed')
    const clear = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Clear stored secret')
    expect(clear).toBeTruthy()
    act(() => clear!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(onChange.mock.calls.map(call => call[0])).toEqual(['typed', ''])
  })

  it('names the project secret a reference binds', () => {
    render(<SecretOverrideInput label="Auth token" value="{{secret.API_TOKEN}}" inheritsValue={false} onChange={vi.fn()} />)
    expect(container.textContent).toContain('Uses project secret API_TOKEN')
    render(<SecretOverrideInput label="Auth token" value="typed-value" inheritsValue={false} onChange={vi.fn()} />)
    expect(container.textContent).not.toContain('Uses project secret')
  })

  it('restores a stored secret when text typed over it is erased', () => {
    const onChange = vi.fn()
    function Stateful() {
      const [value, setValue] = useState<string | undefined>(REDACTED_SECRET)
      return <SecretOverrideInput label="WS-Security password" value={value} inheritsValue={false} onChange={next => { onChange(next); setValue(next) }} />
    }
    render(<Stateful />)
    const input = container.querySelector('input') as HTMLInputElement
    change(input, 'x')
    change(input, '')
    // The server keeps the stored secret: the mask goes back, not undefined (inherit).
    expect(onChange.mock.calls.map(call => call[0])).toEqual(['x', REDACTED_SECRET])
    expect(input.placeholder).toBe('Stored secret (unchanged)')
    change(input, 'yz')
    change(input, 'y')
    change(input, '')
    expect(onChange).toHaveBeenLastCalledWith(REDACTED_SECRET)
  })

  it('returns an emptied typed value to inherited', () => {
    const onChange = vi.fn()
    render(<SecretOverrideInput label="Password" value="abc" inheritsValue onChange={onChange} />)
    change(container.querySelector('input') as HTMLInputElement, '')
    expect(onChange).toHaveBeenLastCalledWith(undefined)
  })

  it('says a typed credential is stored as a run secret that withholds browser screenshots and HAR', () => {
    const hint = () => container.querySelector('.runtime-override-run-secret-hint')?.textContent ?? null
    render(<SecretOverrideInput label="Password" value="typed-literal" inheritsValue={false} onChange={() => {}} />)
    expect(hint()).toBe('Typed credentials are stored as run secrets; browser groups that use them keep no screenshots or HAR.')
    render(<SecretOverrideInput label="Password" value={REDACTED_SECRET} inheritsValue={false} onChange={() => {}} />)
    expect(hint()).not.toBeNull()
    render(<SecretOverrideInput label="Password" value="{{secret.API_PASSWORD}}" inheritsValue={false} onChange={() => {}} />)
    expect(hint()).toBeNull()
    render(<SecretOverrideInput label="Password" value={undefined} inheritsValue onChange={() => {}} />)
    expect(hint()).toBeNull()
    render(<SecretOverrideInput label="Password" value="" inheritsValue onChange={() => {}} />)
    expect(hint()).toBeNull()
  })
})

describe('MaskedTextOverrideInput', () => {
  it('shows the run secret hint for a typed user name only', () => {
    const hint = () => container.querySelector('.runtime-override-run-secret-hint')
    render(<MaskedTextOverrideInput label="User name" value="alice" onChange={() => {}} />)
    expect(hint()).not.toBeNull()
    render(<MaskedTextOverrideInput label="User name" value={undefined} onChange={() => {}} />)
    expect(hint()).toBeNull()
    render(<MaskedTextOverrideInput label="User name" value=" {{secret.USER}} " onChange={() => {}} />)
    expect(hint()).toBeNull()
  })
})

describe('RuntimeOverrideField', () => {
  it('shows the provenance badge always and the reset action only for this layer\'s override', () => {
    const onReset = vi.fn()
    render(
      <>
        <RuntimeOverrideField path="http.request_timeout_ms" label="Request timeout (ms)" provenance="group_override" overridden onReset={onReset}><input /></RuntimeOverrideField>
        <RuntimeOverrideField path="http.connect_timeout_ms" label="Connect timeout (ms)" provenance="script" overridden={false} onReset={() => {}}><input /></RuntimeOverrideField>
      </>,
    )
    const fields = Array.from(container.querySelectorAll('.runtime-override-field'))
    expect(fields.map(field => field.querySelector('.runtime-field-provenance')?.textContent)).toEqual(['Group override', 'Script value'])
    expect(fields[1].querySelector('.runtime-override-reset')).toBeNull()
    const reset = fields[0].querySelector('button[aria-label="Reset to inherited (Request timeout (ms))"]')
    expect(reset).toBeTruthy()
    act(() => reset!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(onReset).toHaveBeenCalledTimes(1)
  })
})

describe('RuntimeOverridePanelList', () => {
  it('renders nothing without entries and resets the clicked path', () => {
    render(<RuntimeOverridePanelList entries={[]} provenance="group_override" onReset={() => {}} />)
    expect(container.innerHTML).toBe('')
    const onReset = vi.fn()
    render(<RuntimeOverridePanelList entries={[{ path: 'http.page_timeout_ms', value: 30000 }, { path: 'http.auth.password', value: REDACTED_SECRET }]} provenance="scenario_default" badgeLabel="Scenario default" onReset={onReset} />)
    expect(Array.from(container.querySelectorAll('.runtime-override-panel-value')).map(value => value.textContent)).toEqual(['30000', 'Stored secret'])
    // Each entry reads by its setting label; the config path stays on hover.
    const labels = Array.from(container.querySelectorAll('.runtime-override-panel-label'))
    expect(labels.map(label => label.textContent)).toEqual(['Whole-page timeout (ms)', 'Authentication password'])
    expect(labels.map(label => label.getAttribute('title'))).toEqual(['http.page_timeout_ms', 'http.auth.password'])
    expect(container.querySelector('code')).toBeNull()
    act(() => container.querySelector('button[aria-label="Reset to inherited (Authentication password)"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(onReset).toHaveBeenCalledWith('http.auth.password')
  })
})

describe('formatOverrideValue', () => {
  it('reads explicit empties, booleans, lists and objects', () => {
    expect(formatOverrideValue(undefined)).toBe('Empty')
    expect(formatOverrideValue(false)).toBe('Disabled')
    expect(formatOverrideValue([])).toBe('None')
    expect(formatOverrideValue(['5xx', '429'])).toBe('5xx, 429')
    expect(formatOverrideValue({ a: 1 })).toBe('1 field set')
  })

  it('never echoes a credential in a section object, a secret leaf or a URL', () => {
    expect(formatOverrideValue({ auth: { password: 'hunter2' }, request_timeout_ms: 5 })).toBe('2 fields set')
    expect(formatOverrideValue('http://user:pw@proxy.example.com:8080')).toBe('http://***@proxy.example.com:8080')
    expect(formatOverrideEntryValue('http', { auth: { password: 'hunter2' } })).toBe('Whole section replaced')
    expect(formatOverrideEntryValue('soap.ws_security.username_token.password', 'hunter2')).toBe('Set (hidden)')
    expect(formatOverrideEntryValue('http.auth.token', REDACTED_SECRET)).toBe('Stored secret')
    expect(formatOverrideEntryValue('http.page_timeout_ms', 30000)).toBe('30000')
  })
})

async function readStylesheet(relativePath: string): Promise<string> {
  // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
  return readFileSync(`${cwd}/src/components/${relativePath}`, 'utf8') as string
}

describe('per-field override actions', () => {
  it('name the field they act on, so repeated actions are told apart outside the reading order', () => {
    const map = (path: string, label: string) => (
      <MapOverrideEditor
        spec={{ path, label, kind: 'map' }}
        effective={{ trace: 'on' }}
        inherited={{ trace: 'on' }}
        overridden={() => true}
        setPath={() => {}}
        resetPath={() => {}}
      />
    )
    render(
      <>
        <SecretOverrideInput label="SASL password" value={REDACTED_SECRET} inheritsValue={false} onChange={() => {}} />
        <SecretOverrideInput label="OAuth client secret" value={REDACTED_SECRET} inheritsValue={false} onChange={() => {}} />
        <SecretOverrideInput label="Truststore password" value={undefined} inheritsValue onChange={() => {}} />
        <ClearableTextOverrideInput label="Transactional ID" value={undefined} inheritsValue onChange={() => {}} />
        <ClearableTextOverrideInput label="Client ID" value={undefined} inheritsValue onChange={() => {}} />
        <MaskedTextOverrideInput label="SASL username" value={undefined} inheritsValue onChange={() => {}} />
        <SecretNameOverrideInput label="SASL password secret name" value={undefined} inheritPlaceholder="Inherit (set)" inheritsValue onChange={() => {}} />
        {map('grpc.metadata', 'Metadata')}
        {map('kafka.headers', 'Record headers')}
      </>,
    )
    const names = Array.from(container.querySelectorAll('button')).map(button => button.getAttribute('aria-label') ?? button.textContent ?? '')
    expect(names).toEqual([
      'Clear stored secret (SASL password)',
      'Clear stored secret (OAuth client secret)',
      'Override with no value (Truststore password)',
      'Override with no value (Transactional ID)',
      'Override with no value (Client ID)',
      'Override with no value (SASL username)',
      'Override with no value (SASL password secret name)',
      'Reset to inherited (Metadata trace)',
      'Remove Metadata trace',
      'Add entry (Metadata)',
      'Reset to inherited (Record headers trace)',
      'Remove Record headers trace',
      'Add entry (Record headers)',
    ])
    // The visible text stays short.
    expect(Array.from(container.querySelectorAll('button')).filter(button => button.textContent === 'Add entry')).toHaveLength(2)
  })

  it('are at least 24 px tall, 44 px on touch screens, without padding the global inline link', async () => {
    const overrideFieldsCss = await readStylesheet('runtime-settings/ScenarioOverrideFields.css')
    // Every declaration the stylesheet gives a selector, across its rules.
    const rule = (selector: string, css: string) => Array.from(css.replace(/\/\*[\s\S]*?\*\//g, '').matchAll(/([^{}]+)\{([^{}]*)\}/g))
      .filter(match => match[1].split(',').map(part => part.trim()).includes(selector))
      .map(match => match[2])
      .join('')
    const coarse = /@media \(pointer: coarse\)\s*\{([\s\S]*?\})\s*\}/.exec(overrideFieldsCss)?.[1] ?? ''
    for (const selector of [
      '.link-button.runtime-override-reset',
      '.link-button.runtime-override-secret-clear',
      '.link-button.runtime-override-secret-restore',
      '.runtime-override-summary .link-button',
      '.runtime-override-active-banner .link-button',
      '.runtime-stale-settings-list .link-button',
      '.runtime-override-input-field .link-button',
      '.link-button.runtime-override-unrecognized-remove',
      '.link-button.runtime-stale-sections-remove',
      '.link-button.runtime-override-action-link',
    ]) {
      const fine = overrideFieldsCss.replace(/@media \(pointer: coarse\)\s*\{[\s\S]*?\}\s*\}/, '')
      expect(rule(selector, fine), selector).toMatch(/min-height:\s*24px/)
      expect(rule(selector, fine), selector).toMatch(/align-self:\s*flex-start/)
      expect(rule(selector, coarse), selector).toMatch(/min-height:\s*44px/)
    }
    expect(rule('.link-button', overrideFieldsCss)).toBe('')

    const indexCss = await readStylesheet('../index.css')
    const forcedColors = /@media \(forced-colors: active\)\s*\{([\s\S]*?\})\s*\}/.exec(indexCss)?.[1] ?? ''
    expect(forcedColors).toContain("[role='radio'][aria-checked='true']")
    const coarseBlocks = (css: string) => Array.from(css.matchAll(/@media \(pointer: coarse\)\s*\{([\s\S]*?\})\s*\}/g)).map(m => m[1]).join('\n')
    const indexCoarse = coarseBlocks(indexCss)
    expect(rule('.btn-sm', indexCoarse)).toMatch(/min-height:\s*44px/)
    expect(rule('.btn-ghost', indexCoarse)).toMatch(/min-height:\s*44px/)
    const testHubCss = await readStylesheet('TestHub.css')
    expect(rule('.scenario-script-select-shell', coarseBlocks(testHubCss))).toMatch(/min-height:\s*44px/)
    // The map rows' Reset to inherited uses the same sized class.
    render(
      <MapOverrideEditor spec={{ path: 'grpc.metadata', label: 'Metadata', kind: 'map' }} effective={{}} inherited={{ trace: 'on' }} overridden={() => true} setPath={() => {}} resetPath={() => {}} />,
    )
    expect(container.querySelector('[aria-label="Reset to inherited (Metadata trace)"]')?.classList.contains('runtime-override-reset')).toBe(true)
    render(
      <WebHttpTab
        web={{
          network_profiles: [{ name: 'Mobile', weight: 1 }],
          data_formatting: { chain: [{ type: 'base64' }] },
          content_checks: [{ left_boundary: 'a', right_boundary: 'b' }],
        }}
        setWeb={() => {}}
      />,
    )
    expect(container.querySelector('[aria-label="Remove network profile 1"]')?.classList.contains('runtime-override-action-link')).toBe(true)
    expect(container.querySelector('[aria-label="Remove transform 1"]')?.classList.contains('runtime-override-action-link')).toBe(true)
    expect(container.querySelector('[aria-label="Remove content check 1"]')?.classList.contains('runtime-override-action-link')).toBe(true)
  })
})

