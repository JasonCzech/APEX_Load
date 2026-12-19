// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import WebHttpTab from './WebHttpTab'
import { type WebRuntimeConfig } from '../../types/scripts'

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

function render(web: WebRuntimeConfig | undefined, setWeb: (next: WebRuntimeConfig | undefined) => void) {
  act(() => {
    root.render(<WebHttpTab web={web} setWeb={setWeb} />)
  })
}

function findButton(text: string): HTMLButtonElement {
  const btn = Array.from(container.querySelectorAll('button')).find(b => (b.textContent || '').trim() === text)
  if (!btn) throw new Error(`button not found: ${text}`)
  return btn as HTMLButtonElement
}

function fieldControl<T extends HTMLElement>(label: string, selector: string): T {
  const owner = Array.from(container.querySelectorAll('label')).find(item => item.querySelector('span')?.textContent === label)
  const control = owner?.querySelector<T>(selector)
  if (!control) throw new Error(`control not found: ${label}`)
  return control
}

function setTextarea(el: HTMLTextAreaElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')!.set!
  setter.call(el, value)
  el.dispatchEvent(new Event('input', { bubbles: true }))
}

describe('WebHttpTab', () => {
  it('parses additional attributes into a key→value map', () => {
    const setWeb = vi.fn()
    render(undefined, setWeb)
    const textarea = fieldControl<HTMLTextAreaElement>('Additional attributes', 'textarea')
    expect(textarea).toBeTruthy()
    act(() => setTextarea(textarea, 'env=prod\nregion=us'))
    expect(setWeb).toHaveBeenCalledWith(expect.objectContaining({ additional_attributes: { env: 'prod', region: 'us' } }))
  })

  it('edits the streaming buffer as whole seconds within the catalog bounds, under the catalog label', () => {
    const setWeb = vi.fn()
    render(undefined, setWeb)
    const input = fieldControl<HTMLInputElement>('Streaming buffer duration (s)', 'input')
    expect(input.step).toBe('1')
    expect(input.min).toBe('0')
    expect(input.max).toBe('3600')
    const type = (value: string) => act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    type('2.5')
    expect(setWeb).toHaveBeenLastCalledWith(expect.objectContaining({ streaming: expect.objectContaining({ buffer_size_seconds: 2 }) }))
    type('99999')
    expect(setWeb).toHaveBeenLastCalledWith(expect.objectContaining({ streaming: expect.objectContaining({ buffer_size_seconds: 3600 }) }))
  })

  it('adds and removes a content check', () => {
    const setWeb = vi.fn()
    render(undefined, setWeb)
    act(() => findButton('Add content check').dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith(expect.objectContaining({ content_checks: [{}] }))

    // Removing the last one keeps an explicit empty list (no checks for this
    // layer) until it is reset, rather than falling back to the inherited list.
    setWeb.mockClear()
    render({ content_checks: [{ text: 'ok' }] }, setWeb)
    act(() => findButton('Remove').dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith({ content_checks: [] })
  })

  it('shows inherited checks read-only and seeds Add from them', () => {
    const setWeb = vi.fn()
    act(() => {
      root.render(<WebHttpTab web={undefined} inheritedWeb={{ content_checks: [{ text: 'a' }, { text: 'b' }, { text: 'c' }] }} setWeb={setWeb} />)
    })
    const inherited = container.querySelector('[data-testid="web-content-checks-inherited"]')
    expect(inherited?.querySelectorAll('li')).toHaveLength(3)
    // No editable rows for inherited entries.
    expect(Array.from(container.querySelectorAll('button')).some(b => b.textContent === 'Remove')).toBe(false)
    act(() => findButton('Add content check').dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(setWeb).toHaveBeenLastCalledWith({ content_checks: [{ text: 'a' }, { text: 'b' }, { text: 'c' }, {}] })
  })

  it('resets a listed empty list through resetPath', () => {
    const resetPath = vi.fn()
    act(() => {
      root.render(<WebHttpTab web={{}} inheritedWeb={{ data_formatting: { chain: [{ type: 'gzip' }] } }} setWeb={vi.fn()} overridden={path => path === 'web_runtime.data_formatting.chain'} resetPath={resetPath} />)
    })
    const none = container.querySelector('[data-testid="web-transform-chain-none"]')
    expect(none?.textContent).toContain('replaces the 1 inherited')
    act(() => none!.querySelector('button')!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(resetPath).toHaveBeenCalledWith('web_runtime.data_formatting.chain')
  })

  it('adds a weighted network profile', () => {
    const setWeb = vi.fn()
    render(undefined, setWeb)
    act(() => findButton('Add network profile').dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith(expect.objectContaining({ network_profiles: [{ name: '', weight: 1, mode: 'custom' }] }))
  })

  it('switches a profile to preset mode when a preset is chosen', () => {
    const setWeb = vi.fn()
    render({ network_profiles: [{ name: 'slow', weight: 1 }] }, setWeb)
    const preset = container.querySelector('select[aria-label="Profile preset"]') as HTMLSelectElement
    act(() => {
      preset.value = 'dsl'
      preset.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(setWeb).toHaveBeenCalledWith(expect.objectContaining({ network_profiles: [expect.objectContaining({ name: 'slow', mode: 'preset', preset: 'dsl' })] }))
  })

  it('writes custom mode when latency is typed into a mode-less profile', () => {
    const setWeb = vi.fn()
    render({ network_profiles: [{ name: 'slow', weight: 1 }] }, setWeb)
    const latency = container.querySelector('input[aria-label="Profile latency"]') as HTMLInputElement
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
    setter.call(latency, '300')
    act(() => latency.dispatchEvent(new Event('input', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith(expect.objectContaining({ network_profiles: [expect.objectContaining({ mode: 'custom', latency_ms: 300 })] }))
  })

  it('shows a stored mode-less profile with the mode it runs with and round-trips jitter and packet loss', () => {
    const setWeb = vi.fn()
    render({ network_profiles: [{ name: 'dsl', weight: 1, preset: 'dsl' }] }, setWeb)
    expect((container.querySelector('select[aria-label="Profile mode"]') as HTMLSelectElement).value).toBe('preset')
    expect(container.querySelector('input[aria-label="Profile latency"]')).toBeNull()
    const loss = container.querySelector('input[aria-label="Profile packet loss"]') as HTMLInputElement
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
    setter.call(loss, '2.5')
    act(() => loss.dispatchEvent(new Event('input', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith(expect.objectContaining({ network_profiles: [expect.objectContaining({ mode: 'preset', preset: 'dsl', packet_loss_pct: 2.5 })] }))
  })

  it('writes custom mode when latency is typed while the network simulation mode inherits', () => {
    const setWeb = vi.fn()
    render(undefined, setWeb)
    const latency = Array.from(container.querySelectorAll('label'))
      .find(label => label.querySelector('span')?.textContent === 'Latency (ms)')
      ?.querySelector('input') as HTMLInputElement
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
    setter.call(latency, '300')
    act(() => latency.dispatchEvent(new Event('input', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith(expect.objectContaining({ network_simulation: { mode: 'custom', latency_ms: 300 } }))
  })

  it('returns the network simulation mode to Inherit when the latency that implied custom is cleared', () => {
    const setWeb = vi.fn()
    render({ network_simulation: { mode: 'custom', latency_ms: 300 } }, setWeb)
    const latency = Array.from(container.querySelectorAll('label'))
      .find(label => label.querySelector('span')?.textContent === 'Latency (ms)')
      ?.querySelector('input') as HTMLInputElement
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
    setter.call(latency, '')
    act(() => latency.dispatchEvent(new Event('input', { bubbles: true })))
    const last = setWeb.mock.calls[setWeb.mock.calls.length - 1][0]
    expect(last?.network_simulation?.mode).toBeUndefined()
  })

  it('keeps a Custom mode picked in the Mode select after a value is typed and cleared again', () => {
    let web: WebRuntimeConfig | undefined
    const setWeb = (next: WebRuntimeConfig | undefined) => {
      web = next
      render(web, setWeb)
    }
    render(web, setWeb)
    const field = (label: string, tag: 'input' | 'select') => Array.from(container.querySelectorAll('label'))
      .find(candidate => candidate.querySelector('span')?.textContent === label)
      ?.querySelector(tag) as HTMLInputElement & HTMLSelectElement
    const selectSetter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!
    const inputSetter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
    selectSetter.call(field('Mode', 'select'), 'custom')
    act(() => field('Mode', 'select').dispatchEvent(new Event('change', { bubbles: true })))
    inputSetter.call(field('Latency (ms)', 'input'), '300')
    act(() => field('Latency (ms)', 'input').dispatchEvent(new Event('input', { bubbles: true })))
    expect(web?.network_simulation).toEqual({ mode: 'custom', latency_ms: 300 })
    inputSetter.call(field('Latency (ms)', 'input'), '')
    act(() => field('Latency (ms)', 'input').dispatchEvent(new Event('input', { bubbles: true })))
    expect(web?.network_simulation?.mode).toBe('custom')
    expect(field('Mode', 'select').value).toBe('custom')
  })

  it('forgets a picked mode once the network simulation block is cleared from outside', () => {
    let web: WebRuntimeConfig | undefined
    const setWeb = (next: WebRuntimeConfig | undefined) => {
      web = next
      render(web, setWeb)
    }
    render(web, setWeb)
    const field = (label: string, tag: 'input' | 'select') => Array.from(container.querySelectorAll('label'))
      .find(candidate => candidate.querySelector('span')?.textContent === label)
      ?.querySelector(tag) as HTMLInputElement & HTMLSelectElement
    const selectSetter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!
    selectSetter.call(field('Mode', 'select'), 'custom')
    act(() => field('Mode', 'select').dispatchEvent(new Event('change', { bubbles: true })))
    expect(web?.network_simulation?.mode).toBe('custom')
    // Reset to inherited from outside the tab, then a stored preset block arrives.
    setWeb(undefined)
    setWeb({ network_simulation: { mode: 'preset', preset: 'dsl' } } as WebRuntimeConfig)
    selectSetter.call(field('Preset', 'select'), '')
    act(() => field('Preset', 'select').dispatchEvent(new Event('change', { bubbles: true })))
    // The preset implied its mode, and nothing was picked since the reset.
    expect(web?.network_simulation?.mode).toBeUndefined()
  })

  it('writes preset mode when a preset is picked while the network simulation mode inherits', () => {
    const setWeb = vi.fn()
    render(undefined, setWeb)
    const preset = Array.from(container.querySelectorAll('label'))
      .find(label => label.querySelector('span')?.textContent === 'Preset')
      ?.querySelector('select') as HTMLSelectElement
    const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!
    setter.call(preset, 'dsl')
    act(() => preset.dispatchEvent(new Event('change', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith(expect.objectContaining({ network_simulation: { mode: 'preset', preset: 'dsl' } }))
  })

  it('shows a readable hint beside profile latency and jitter', () => {
    render({ network_profiles: [{ name: 'slow', weight: 1, mode: 'custom', latency_ms: 300, jitter_ms: 1500 }] }, vi.fn())
    expect(container.textContent).toContain('300 ms (0.3 s)')
    expect(container.textContent).toContain('1500 ms (1.5 s)')
  })

  it('flags a preset-mode profile with no preset', () => {
    render({ network_profiles: [{ name: 'slow', weight: 1, mode: 'preset' }] }, vi.fn())
    expect(container.textContent).toContain('Choose a preset, or this profile applies no shaping.')
  })

  it('collapses to undefined when the last field is cleared', () => {
    const setWeb = vi.fn()
    render({ source_ips: ['10.0.0.1'] }, setWeb)
    const sourceInput = fieldControl<HTMLInputElement>('Source IPs', 'input')
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
    setter.call(sourceInput, '')
    act(() => sourceInput.dispatchEvent(new Event('input', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith(undefined)
  })

  it('collapses nested objects whose final value is cleared', () => {
    const setWeb = vi.fn()
    render({ network_simulation: { mode: 'preset' } }, setWeb)
    const networkMode = Array.from(container.querySelectorAll('label'))
      .find(label => label.querySelector('span')?.textContent === 'Mode')
      ?.querySelector('select') as HTMLSelectElement
    const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set
    setter?.call(networkMode, '')
    act(() => networkMode.dispatchEvent(new Event('change', { bubbles: true })))
    expect(setWeb).toHaveBeenCalledWith(undefined)
  })

  it('retains source-IP validation in the shared runtime editor', () => {
    render({ source_ips: ['999.10.10.10'] }, vi.fn())
    const sourceInput = fieldControl<HTMLInputElement>('Source IPs', 'input')
    expect(sourceInput.getAttribute('aria-invalid')).toBe('true')
    expect(container.textContent).toContain('Enter valid IPv4 or IPv6 addresses.')
  })
})

describe('WebHttpTab enum vocabulary', () => {
  // These option values are wire values the Go validator enforces
  // (pkg/dsl/validate.go validateWebRuntimeIssues). Emitting anything else made
  // the whole override save fail server-side, so lock the vocabularies here.
  const optionValues = (labelText: string): string[] => {
    const select = Array.from(container.querySelectorAll('label'))
      .find(label => (label.querySelector('span')?.textContent || '') === labelText)
      ?.querySelector('select') as HTMLSelectElement | undefined
    expect(select, `select ${labelText}`).toBeDefined()
    return Array.from(select!.options).map(option => option.value).filter(Boolean)
  }

  it('emits only validator-accepted wire values', () => {
    render({ content_checks: [{ text: 'ok' }] }, vi.fn())
    expect(optionValues('Filter mode')).toEqual(['none', 'allow_list', 'block_list'])
    // Two "Mode" selects render (network simulation, then streaming).
    const modeSelects = Array.from(container.querySelectorAll('label'))
      .filter(label => (label.querySelector('span')?.textContent || '') === 'Mode')
      .map(label => label.querySelector('select') as HTMLSelectElement)
    expect(modeSelects).toHaveLength(2)
    expect(Array.from(modeSelects[0].options).map(option => option.value).filter(Boolean)).toEqual(['max', 'preset', 'custom'])
    expect(Array.from(modeSelects[1].options).map(option => option.value).filter(Boolean)).toEqual(['adaptive', 'fixed'])
    expect(optionValues('Preset')).toEqual(['56k', 'dsl', 't1', '10mbps', '3g', '4g', 'lte', '5g_sub6', '5g_mmwave', 'fiber'])
    expect(optionValues('Bandwidth estimation')).toEqual(['rolling', 'instant'])
    expect(optionValues('Scope')).toEqual(['any_response', 'main_document', 'resource'])
  })

  it('writes only the auto-detect leaf, never copying the inherited transform chain into the section', () => {
    const setWeb = vi.fn()
    act(() => {
      root.render(<WebHttpTab web={undefined} inheritedWeb={{ data_formatting: { chain: [{ type: 'base64_decode' }] } }} setWeb={setWeb} />)
    })
    const autoDetect = container.querySelector('select[aria-label="Auto-detect formatting"]') as HTMLSelectElement
    // Inherit, or this layer's own Enabled / Disabled.
    expect(autoDetect.value).toBe('')
    expect(autoDetect.options[0].textContent).toBe('Inherit (Disabled)')
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(autoDetect, 'true')
      autoDetect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(setWeb).toHaveBeenLastCalledWith({ data_formatting: { auto_detect: true } })
  })

  it('offers exactly the transforms the validator accepts and keeps an unsupported stored one visible', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const validateGo = readFileSync(`${cwd}/../pkg/dsl/validate.go`, 'utf8') as string
    const body = /func isAllowedDataFormattingTransform\(value string\) bool \{([\s\S]*?)\n\}/.exec(validateGo)?.[1] ?? ''
    const accepted = Array.from(body.matchAll(/"([a-z0-9_]+)"/g), match => match[1])
    expect(accepted.length).toBeGreaterThan(0)

    const setWeb = vi.fn()
    render({ data_formatting: { chain: [{ type: 'base64' }, { type: 'base64_decode' }] } }, setWeb)
    const selects = Array.from(container.querySelectorAll<HTMLSelectElement>('select[aria-label="Transform type"]'))
    expect(selects).toHaveLength(2)
    const enabledValues = (select: HTMLSelectElement) => Array.from(select.options).filter(option => !option.disabled && option.value !== '').map(option => option.value)
    expect(enabledValues(selects[0])).toEqual(accepted)
    expect(selects[0].value).toBe('base64')
    // A stored value the validator refuses stays shown so it can be replaced, but is not offered anew.
    expect(selects[1].value).toBe('base64_decode')
    const stored = Array.from(selects[1].options).find(option => option.value === 'base64_decode')
    expect(stored?.disabled).toBe(true)
    expect(stored?.textContent).toBe('base64_decode (stored value, not supported here)')
    expect(enabledValues(selects[1])).toEqual(accepted)
    expect(container.querySelector('[placeholder*="base64_decode"]')).toBeNull()

    act(() => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(selects[1], 'gzip')
      selects[1].dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(setWeb).toHaveBeenLastCalledWith({ data_formatting: { chain: [{ type: 'base64' }, { type: 'gzip' }] } })
  })

  it('labels every content check scope option differently and keeps a stored any_response selected', () => {
    render({ content_checks: [{ text: 'ok', scope: 'any_response' }, { text: 'ok' }] }, vi.fn())
    const scopes = Array.from(container.querySelectorAll('label'))
      .filter(label => (label.querySelector('span')?.textContent || '') === 'Scope')
      .map(label => label.querySelector('select') as HTMLSelectElement)
    expect(scopes).toHaveLength(2)
    const texts = Array.from(scopes[0].options).map(option => option.textContent)
    expect(new Set(texts).size).toBe(texts.length)
    expect(scopes[0].value).toBe('any_response')
    expect(scopes[1].value).toBe('')
    expect(scopes[1].options[scopes[1].selectedIndex].textContent).toBe('Default (any response)')
  })

  it('names inherited values by their labels, in the one Inherit format', () => {
    act(() => {
      root.render(<WebHttpTab web={{ network_profiles: [{ name: 'Mobile', weight: 1 }] }} inheritedWeb={{ network_simulation: { mode: 'preset', preset: 'dsl', jitter_ms: 20 }, streaming: { mode: 'fixed' } }} setWeb={vi.fn()} />)
    })
    const firstOption = (selector: string) => container.querySelector<HTMLSelectElement>(selector)?.options[0]?.textContent
    expect(firstOption('select[aria-label="Profile mode"]')).toBe('Inherit (Preset)')
    expect(firstOption('select[aria-label="Profile preset"]')).toBe('Inherit (DSL)')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Profile jitter"]')?.placeholder).toBe('Inherit (20)')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Profile packet loss"]')?.placeholder).toBe('Inherit (not set)')
    const options = Array.from(container.querySelectorAll('option')).map(option => option.textContent ?? '')
    expect(options).toContain('Inherit (Fixed bitrate)')
    expect(options.filter(text => text === 'Inherit' || /Inherit \([a-z0-9]+_[a-z_]+\)/.test(text))).toEqual([])
  })

  it('keeps each inherited list note outside the label of its field, worded for how that field is edited', () => {
    act(() => {
      root.render(
        <WebHttpTab
          web={undefined}
          inheritedWeb={{ source_ips: ['10.1.1.1'], download_filters: { hosts: ['cdn.example.test'] }, additional_attributes: { a: '1' }, content_checks: [{ text: 'ok' }] }}
          setWeb={vi.fn()}
        />,
      )
    })
    for (const testId of ['web-source-ips-inherited', 'web-filter-hosts-inherited', 'web-additional-attributes-inherited', 'web-content-checks-inherited']) {
      const note = container.querySelector(`[data-testid="${testId}"]`)
      expect(note, testId).not.toBeNull()
      expect(note!.closest('label'), testId).toBeNull()
    }
    // A label wraps only its own field: no buttons or lists inside it.
    expect(Array.from(container.querySelectorAll('label')).filter(label => label.querySelector('button, ul'))).toEqual([])
    // A typed field starts empty; a list edited with Add starts from the inherited entries.
    const sourceNote = container.querySelector('[data-testid="web-source-ips-inherited"] p')?.textContent
    expect(sourceNote).toBe('Inherited source IPs (1). What you type here replaces the inherited source IPs for this layer. To keep them, use Edit inherited source IPs here first.')
    expect(sourceNote).not.toContain('copied in first')
    expect(container.querySelector('[data-testid="web-content-checks-inherited"] p')?.textContent).toBe('Inherited content checks (1). Adding here replaces the inherited content checks for this layer; the first Add starts from the inherited entries, so you can keep them.')
  })

  it('shows Inherit placeholders on the list fields and keeps the examples in hints', () => {
    act(() => {
      root.render(<WebHttpTab web={undefined} inheritedWeb={{ source_ips: ['10.1.1.1'] }} setWeb={vi.fn()} />)
    })
    expect(fieldControl<HTMLInputElement>('Source IPs', 'input').placeholder).toBe('Inherit (10.1.1.1)')
    expect(fieldControl<HTMLInputElement>('Filter hosts', 'input').placeholder).toBe('Inherit (not set)')
    expect(fieldControl<HTMLTextAreaElement>('Additional attributes', 'textarea').placeholder).toBe('Inherit (not set)')
    expect(container.textContent).toContain('for example cdn.example.com, static.example.com')
  })
})

describe('WebHttpTab inputs typed one key at a time', () => {
  let latest: WebRuntimeConfig | undefined
  function Stateful({ initial }: { initial?: WebRuntimeConfig }) {
    const [web, setWeb] = useState<WebRuntimeConfig | undefined>(initial)
    latest = web
    return <WebHttpTab web={web} setWeb={setWeb} />
  }
  function typeKeys(element: HTMLInputElement | HTMLTextAreaElement, text: string) {
    const prototype = element instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
    for (const character of text) {
      act(() => {
        Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, element.value + character)
        element.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
  }
  const field = <T extends HTMLElement>(label: string) =>
    Array.from(container.querySelectorAll('label')).find(node => node.querySelector('span')?.textContent === label)!.querySelector<T>('input, textarea')!

  it('stores additional attributes typed as key=value lines', () => {
    act(() => root.render(<Stateful />))
    const attributes = field<HTMLTextAreaElement>('Additional attributes')
    typeKeys(attributes, 'env=prod\nregion=us')
    expect(latest?.additional_attributes).toEqual({ env: 'prod', region: 'us' })
  })

  it('stores comma-separated source IPs and filter hosts as separate entries', () => {
    act(() => root.render(<Stateful />))
    typeKeys(field<HTMLInputElement>('Source IPs'), '10.0.0.1,10.0.0.2')
    expect(latest?.source_ips).toEqual(['10.0.0.1', '10.0.0.2'])
    const hosts = field<HTMLInputElement>('Filter hosts')
    typeKeys(hosts, 'a.com, b.com')
    expect(hosts.value).toBe('a.com, b.com')
    expect(latest?.download_filters?.hosts).toEqual(['a.com', 'b.com'])
  })

  it('stores transform options typed as key=value lines', () => {
    act(() => root.render(<Stateful initial={{ data_formatting: { chain: [{ type: 'gzip' }] } }} />))
    typeKeys(field<HTMLTextAreaElement>('Options'), 'k=v\nk2=v2')
    expect(latest?.data_formatting?.chain).toEqual([{ type: 'gzip', options: { k: 'v', k2: 'v2' } }])
  })
})
