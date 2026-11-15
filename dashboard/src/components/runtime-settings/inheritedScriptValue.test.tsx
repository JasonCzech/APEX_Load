// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { RUNTIME_FIELD_SOURCE_LABEL } from '../runtimeSettingsModel'
import { InheritedScriptValueProvider, ScriptValueInheritText } from './inheritedScriptValue'
import { INHERIT_SCRIPT_VALUE } from './inheritedScriptValueState'
import { RuntimeOverrideField, TriStateOverrideSelect } from './ScenarioOverrideFields'
import { RUNTIME_VALUE_PROVENANCE_LABELS } from './runtimeValueProvenance'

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
  vi.restoreAllMocks()
})

describe('ScriptValueInheritText', () => {
  it('rewrites inherit placeholders and empty options in nested host elements and fragments only', () => {
    const errors = vi.spyOn(console, 'error').mockImplementation(() => {})
    act(() => root.render(
      <ScriptValueInheritText unknown>
        <label><span>Timeout</span><input placeholder="Inherit (60000)" /></label>
        <>
          <select defaultValue=""><option value="">Inherit (Enabled)</option><option value="true">Enabled</option></select>
          {['a', 'b'].map(key => <input key={key} placeholder={key === 'a' ? 'Inherit (not set)' : 'cdn.example.com'} />)}
        </>
      </ScriptValueInheritText>,
    ))
    const inputs = Array.from(container.querySelectorAll('input')).map(input => input.placeholder)
    expect(inputs).toEqual([INHERIT_SCRIPT_VALUE, INHERIT_SCRIPT_VALUE, 'cdn.example.com'])
    expect(Array.from(container.querySelectorAll('option')).map(option => option.textContent)).toEqual([INHERIT_SCRIPT_VALUE, 'Enabled'])
    // A static child list stays static: no key warnings.
    expect(errors).not.toHaveBeenCalled()
  })

  it('leaves the tree as it is while the script value is known', () => {
    act(() => root.render(<ScriptValueInheritText unknown={false}><input placeholder="Inherit (60000)" /></ScriptValueInheritText>))
    expect(container.querySelector('input')!.placeholder).toBe('Inherit (60000)')
  })
})

describe('RuntimeOverrideField and TriStateOverrideSelect on a mount with no single script', () => {
  const renderField = (unknownPaths: string[]) => act(() => root.render(
    <InheritedScriptValueProvider unknown={paths => paths.some(path => unknownPaths.includes(path))}>
      <RuntimeOverrideField path="http.keep_alive" label="Keep-alive" provenance="engine_default" overridden={false} onReset={() => {}}>
        <TriStateOverrideSelect label="Keep-alive" value={undefined} inheritedValue onChange={() => {}} />
      </RuntimeOverrideField>
      <RuntimeOverrideField path="http.request_timeout_ms" label="Timeout" provenance="engine_default" overridden={false} onReset={() => {}}>
        <label><span>Timeout</span><input placeholder="Inherit (60000)" /></label>
      </RuntimeOverrideField>
    </InheritedScriptValueProvider>,
  ))

  it('says the script decides where no row below states the field', () => {
    renderField(['http.keep_alive', 'http.request_timeout_ms'])
    expect(container.querySelector('option')!.textContent).toBe(INHERIT_SCRIPT_VALUE)
    expect(container.querySelector('input')!.placeholder).toBe(INHERIT_SCRIPT_VALUE)
  })

  it('keeps the concrete value where a row below states it', () => {
    renderField(['http.request_timeout_ms'])
    expect(container.querySelector('option')!.textContent).toBe('Inherit (Enabled)')
    expect(container.querySelector('input')!.placeholder).toBe(INHERIT_SCRIPT_VALUE)
  })
})

describe('provenance vocabulary', () => {
  it('names each layer the same way on the Summary and on the field badges', () => {
    expect(RUNTIME_FIELD_SOURCE_LABEL.group).toBe(RUNTIME_VALUE_PROVENANCE_LABELS.group_override)
    expect(RUNTIME_FIELD_SOURCE_LABEL.scenario).toBe(RUNTIME_VALUE_PROVENANCE_LABELS.scenario_default)
    expect(RUNTIME_FIELD_SOURCE_LABEL.script).toBe(RUNTIME_VALUE_PROVENANCE_LABELS.script)
    expect(RUNTIME_FIELD_SOURCE_LABEL.engine).toBe(RUNTIME_VALUE_PROVENANCE_LABELS.engine_default)
  })
})
