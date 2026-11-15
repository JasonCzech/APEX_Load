// @vitest-environment jsdom
import { act, useState, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../../types/scripts'
import DebugSessionOverridesPanel from '../DebugSessionOverridesPanel'
import { DEBUG_OVERRIDE_FIELDS } from '../debugSessionOverrideFields'
import { openRuntimeView } from './groupEditorTestNavigation'
import RuntimeSettingsGroupEditor from '../RuntimeSettingsGroupEditor'
import { editorRuntimeFieldLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'
import { HTTP_SOAP_OVERRIDE_FIELD_SPECS } from '../runtime-settings/httpSoapOverrideFieldSpecs'
import { HttpSoapSpecOverrideFields, type HttpSoapSpecOverrideContext } from './HttpSoapSpecOverrideFields'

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

function changeValue(element: HTMLInputElement | HTMLSelectElement, value: string) {
  const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  act(() => {
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

describe('HTTP and SOAP fields rendered from the shared field specs', () => {
  it('renders every shared-control spec in the scenario editor on its HTTP sub-tab, with its catalog label', () => {
    act(() => root.render(
      <RuntimeSettingsGroupEditor
        groups={[{ name: 'Checkout', scriptId: 's1', protocol: 'http' }]}
        focusedIndex={0}
        onFocusChange={() => {}}
        overrides={[undefined]}
        onChange={() => {}}
        onApplyToGroups={() => {}}
      />,
    ))
    const shared = HTTP_SOAP_OVERRIDE_FIELD_SPECS.filter(spec => !spec.editor)
    expect(shared.length).toBeGreaterThan(25)
    for (const spec of shared) {
      expect(spec.tab).not.toBe('soap')
      // Each HTTP panel is a sub-section of its catalog group.
      openRuntimeView(container, runtimeConfigField(spec.path)!.group)
      const panel = `[data-http-subtab-panel="${spec.tab}"]`
      const control = container.querySelector(`${panel} [data-override-path="${spec.path}"] [data-http-soap-spec="${spec.path}"], ${panel} [data-override-path="${spec.path}"][data-http-soap-spec="${spec.path}"]`)
      expect(control, spec.path).toBeTruthy()
      expect(control?.textContent, spec.path).toContain(editorRuntimeFieldLabel(spec.path))
    }
  })

  it.each([
    ['http', { base_url: 'https://shop.example.test' }],
    ['soap', { base_url: 'https://soap.example.test', soap: { version: '1.1', ws_security: { username_token: { username: 'svc' } } } }],
  ] as const)('renders every debug spec of a %s script in the debugger session panel', async (protocol, config) => {
    const script: ScriptDefinition = { name: 'Checkout', version: '1.0', protocol, config: { ...config }, actions: [] }
    await act(async () => {
      root.render(
        <DebugSessionOverridesPanel script={script} onChange={() => {}} disabled={false} storedUnmodified ignoreThinkTime={false} />,
      )
    })
    const specs = HTTP_SOAP_OVERRIDE_FIELD_SPECS.filter(spec => spec.debug && (protocol === 'soap' || !spec.path.startsWith('soap.')))
    expect(specs.length).toBeGreaterThan(protocol === 'soap' ? 30 : 20)
    for (const spec of specs) {
      const group = DEBUG_OVERRIDE_FIELDS.find(field => field.path === spec.path)!.group
      const pill = container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${group}"]`)
      expect(pill, `${spec.path} -> ${group}`).toBeTruthy()
      await act(async () => { pill!.click() })
      expect(container.querySelector(`[data-override-path="${spec.path}"]`), spec.path).toBeTruthy()
    }
  })
})

describe('HttpSoapSpecOverrideFields', () => {
  function context(overrides: Record<string, unknown>, inherited: Record<string, unknown> = {}) {
    const ctx = {
      overridden: (path: string) => Object.prototype.hasOwnProperty.call(overrides, path),
      overrideValue: (path: string) => overrides[path],
      boolOverride: (path: string) => (path in overrides ? Boolean(overrides[path]) : undefined),
      stringOverride: (path: string) => (path in overrides ? String(overrides[path] ?? '') : undefined),
      triInherited: (_path: string, inheritedValue: boolean) => inheritedValue,
      inheritedAt: (path: string) => inherited[path],
      effectiveAt: (path: string) => overrides[path] ?? inherited[path],
      setPath: vi.fn<(path: string, value: unknown) => void>(),
      setExplicitEmpty: vi.fn<(path: string) => void>(),
      renderField: (path: string, _label: string, control: ReactNode) => <div key={path} data-override-path={path}>{control}</div>,
    } satisfies HttpSoapSpecOverrideContext
    return ctx
  }
  const control = <T extends Element>(path: string, selector: string) =>
    container.querySelector<T>(`[data-override-path="${path}"] ${selector}`)!

  it('writes the explicit none of an HTTP version apart from Inherit, and names the inherited policy', () => {
    const ctx = context({}, { 'http.version': '2' })
    act(() => root.render(<HttpSoapSpecOverrideFields tab="connection" ctx={ctx} />))
    const select = control<HTMLSelectElement>('http.version', 'select')
    expect(select.options[0].textContent).toBe('Inherit (HTTP/2 required (no fallback))')
    changeValue(select, '__explicit_empty__')
    expect(ctx.setExplicitEmpty).toHaveBeenCalledWith('http.version')
    changeValue(select, '')
    expect(ctx.setPath).toHaveBeenLastCalledWith('http.version', undefined)
  })

  it('returns a timeout to inherited on 0 and keeps whole milliseconds above it', () => {
    const ctx = context({ 'http.connect_timeout_ms': 2500 })
    act(() => root.render(<HttpSoapSpecOverrideFields tab="timeouts" ctx={ctx} />))
    const input = control<HTMLInputElement>('http.connect_timeout_ms', 'input')
    expect(input.min).toBe('1')
    changeValue(input, '0')
    expect(ctx.setPath).toHaveBeenLastCalledWith('http.connect_timeout_ms', undefined)
    changeValue(input, '1500.7')
    expect(ctx.setPath).toHaveBeenLastCalledWith('http.connect_timeout_ms', 1500)
  })

  it('writes a comma separated host list and inherits when it is emptied', () => {
    const ctx = context({}, { 'http.proxy.no_proxy': ['localhost'] })
    act(() => root.render(<HttpSoapSpecOverrideFields tab="proxy" ctx={ctx} />))
    const input = control<HTMLInputElement>('http.proxy.no_proxy', 'input')
    expect(input.placeholder).toBe('Inherit (localhost)')
    changeValue(input, 'a.test, b.test')
    expect(ctx.setPath).toHaveBeenLastCalledWith('http.proxy.no_proxy', ['a.test', 'b.test'])
    changeValue(input, ' , ')
    expect(ctx.setPath).toHaveBeenLastCalledWith('http.proxy.no_proxy', undefined)
  })

  it('keeps a typed comma so a second host can be typed', () => {
    let latest: Record<string, unknown> = {}
    function Stateful() {
      const [overrides, setOverrides] = useState<Record<string, unknown>>({})
      latest = overrides
      const ctx = { ...context(overrides), setPath: (path: string, value: unknown) => setOverrides(current => ({ ...current, [path]: value })) }
      return <HttpSoapSpecOverrideFields tab="proxy" ctx={ctx} />
    }
    act(() => root.render(<Stateful />))
    const input = control<HTMLInputElement>('http.proxy.no_proxy', 'input')
    for (const character of 'a.test, b.test') changeValue(input, input.value + character)
    expect(input.value).toBe('a.test, b.test')
    expect(latest['http.proxy.no_proxy']).toEqual(['a.test', 'b.test'])
  })

  it('places a tab note after the field it belongs to', () => {
    const ctx = context({})
    act(() => root.render(<HttpSoapSpecOverrideFields tab="tls" ctx={ctx} after={{ 'http.tls.max_version': <p data-testid="note">note</p> }} />))
    const order = Array.from(container.children).map(child => child.getAttribute('data-override-path') ?? child.getAttribute('data-testid'))
    expect(order.indexOf('note')).toBe(order.indexOf('http.tls.max_version') + 1)
  })
})
