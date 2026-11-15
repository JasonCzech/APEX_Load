// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { HTTPQUICSettingsFields } from '../HTTPQUICSettingsFields'
import { HTTPReplayPolicyFields } from '../HTTPReplayPolicyFields'
import { RUNTIME_FIELD_SOURCE_LABEL } from '../runtimeSettingsModel'
import NetworkProfileRows from '../runtimeTabs/NetworkProfileRows'
import WebHttpTab from '../runtimeTabs/WebHttpTab'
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

  it('rewrites an empty option whose inherit text is built from JSX expressions', () => {
    const version = 'SOAP 1.1'
    act(() => root.render(
      <ScriptValueInheritText unknown>
        <select defaultValue=""><option value="">Inherit ({version})</option><option value="1.2">SOAP 1.2</option></select>
      </ScriptValueInheritText>,
    ))
    expect(container.querySelector('option')!.textContent).toBe(INHERIT_SCRIPT_VALUE)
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

describe('section-wide controls on a mount with no single script', () => {
  // The scope-wide editor's rule: unknown unless the row below states an overlapping path.
  const below = (listed: string[]) => (paths: readonly string[]) => !paths.some(path => listed.some(row =>
    path === row || path.startsWith(`${row}.`) || row.startsWith(`${path}.`)))
  const optionOf = (labelText: string) => Array.from(container.querySelectorAll('label'))
    .find(label => label.querySelector(':scope > span')?.textContent === labelText)!.querySelector('option')!.textContent
  const placeholderOf = (labelText: string) => Array.from(container.querySelectorAll('label'))
    .find(label => label.querySelector(':scope > span')?.textContent === labelText)!.querySelector('input')!.placeholder

  it('keeps each HTTP policy field unknown when the row below states another HTTP leaf', () => {
    const inherited = { dns_cache: true, ip_version: 'ipv4' as const, receive_buffer_bytes: 4096 }
    const render = (listed: string[]) => act(() => root.render(
      <InheritedScriptValueProvider unknown={below(listed)}>
        <HTTPReplayPolicyFields section="connection" inherited={inherited} onChange={() => {}} />
      </InheritedScriptValueProvider>,
    ))
    render(['http.keep_alive'])
    expect(optionOf('Per-VUser DNS cache')).toBe(INHERIT_SCRIPT_VALUE)
    expect(optionOf('IP family')).toBe(INHERIT_SCRIPT_VALUE)
    expect(placeholderOf('Response read buffer (bytes)')).toBe(INHERIT_SCRIPT_VALUE)
    render(['http.dns_cache'])
    expect(optionOf('Per-VUser DNS cache')).toBe('Inherit (Enabled)')
    expect(optionOf('IP family')).toBe(INHERIT_SCRIPT_VALUE)
  })

  it('keeps each QUIC field unknown when the row below states another HTTP leaf', () => {
    const render = (listed: string[]) => act(() => root.render(
      <InheritedScriptValueProvider unknown={below(listed)}>
        <HTTPQUICSettingsFields inherited={{ keep_alive_ms: 15000 }} overrideLayer onChange={() => {}} />
      </InheritedScriptValueProvider>,
    ))
    render(['http.quic.alt_svc_cache'])
    expect(placeholderOf('Keep-alive interval (ms)')).toBe(INHERIT_SCRIPT_VALUE)
    render(['http.quic.keep_alive_ms'])
    expect(placeholderOf('Keep-alive interval (ms)')).toBe('Inherit (15,000)')
    expect(optionOf('Alt-Svc cache')).toBe(INHERIT_SCRIPT_VALUE)
  })

  it('keeps each Web/HTTP field unknown when the row below states another Web/HTTP leaf', () => {
    act(() => root.render(
      <InheritedScriptValueProvider unknown={below(['web_runtime.streaming.mode'])}>
        <WebHttpTab web={undefined} inheritedWeb={{ streaming: { mode: 'adaptive' }, network_simulation: { mode: 'custom', latency_ms: 40 } }} setWeb={() => {}} />
      </InheritedScriptValueProvider>,
    ))
    const selects = Array.from(container.querySelectorAll<HTMLLabelElement>('label[data-inherit-path]'))
    const at = (path: string) => selects.find(label => label.dataset.inheritPath === path)!
    expect(at('web_runtime.streaming.mode').querySelector('option')!.textContent).not.toBe(INHERIT_SCRIPT_VALUE)
    expect(at('web_runtime.streaming.mode').querySelector('option')!.textContent).toMatch(/^Inherit \(/)
    expect(at('web_runtime.network_simulation.mode').querySelector('option')!.textContent).toBe(INHERIT_SCRIPT_VALUE)
    expect(at('web_runtime.network_simulation.latency_ms').querySelector('input')!.placeholder).toBe(INHERIT_SCRIPT_VALUE)
  })

  it('names a profile row\'s inherited network simulation only where a layer states it', () => {
    const render = (listed: string[], statedHere: string[] = []) => act(() => root.render(
      <InheritedScriptValueProvider unknown={below(listed)}>
        <NetworkProfileRows profiles={[{ name: 'Slow', weight: 1 }]} inherited={{ mode: 'custom', latency_ms: 40 }} statedByThisLayer={path => statedHere.includes(path)} onChange={() => {}} />
      </InheritedScriptValueProvider>,
    ))
    render(['web_runtime.source_ips'])
    expect(optionOf('Mode')).toBe(INHERIT_SCRIPT_VALUE)
    expect(placeholderOf('Latency (ms)')).toBe(INHERIT_SCRIPT_VALUE)
    render(['web_runtime.network_simulation.latency_ms'])
    expect(placeholderOf('Latency (ms)')).toBe('Inherit (40)')
    expect(optionOf('Mode')).toBe(INHERIT_SCRIPT_VALUE)
    render([], ['web_runtime.network_simulation.mode'])
    expect(optionOf('Mode')).toBe('Inherit (Custom)')
    expect(placeholderOf('Latency (ms)')).toBe(INHERIT_SCRIPT_VALUE)
  })

  it('keeps a profile row\'s other simulation fields unknown when the edited layer states one leaf', () => {
    const render = (overridden?: (path: string) => boolean) => act(() => root.render(
      <InheritedScriptValueProvider unknown={below(['web_runtime.network_simulation.jitter_ms'])}>
        <WebHttpTab
          web={{ network_simulation: { latency_ms: 50 }, network_profiles: [{ name: 'Slow', weight: 1 }] }}
          inheritedWeb={{ network_simulation: { jitter_ms: 20, bandwidth_kbps: 900 } }}
          overridden={overridden}
          setWeb={() => {}}
        />
      </InheritedScriptValueProvider>,
    ))
    const profileField = (aria: string) => container.querySelector<HTMLElement>(`[data-testid="network-profile-row"] [aria-label="${aria}"]`)!
    render()
    // The layer's own leaf is known, the row below states jitter, every other leaf is each script's.
    expect((profileField('Profile latency') as HTMLInputElement).placeholder).toBe('Inherit (50)')
    expect((profileField('Profile jitter') as HTMLInputElement).placeholder).toBe('Inherit (20)')
    expect((profileField('Profile bandwidth') as HTMLInputElement).placeholder).toBe(INHERIT_SCRIPT_VALUE)
    expect((profileField('Profile packet loss') as HTMLInputElement).placeholder).toBe(INHERIT_SCRIPT_VALUE)
    expect((profileField('Profile preset') as HTMLSelectElement).options[0].textContent).toBe(INHERIT_SCRIPT_VALUE)
    // A v1 whole-section row covers every leaf: what it omits runs unset.
    render(path => path.startsWith('web_runtime'))
    expect((profileField('Profile latency') as HTMLInputElement).placeholder).toBe('Inherit (50)')
    expect((profileField('Profile bandwidth') as HTMLInputElement).placeholder).toBe('Inherit (not set)')
    expect((profileField('Profile jitter') as HTMLInputElement).placeholder).toBe('Inherit (not set)')
  })
})
