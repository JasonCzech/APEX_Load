// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { ThinkTimeRuntimeSection } from './ScriptRuntimeSettingsThinkTimeSection'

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

function script(protocol: string, config: Partial<ScriptDefinition['config']> = {}, extra: Partial<ScriptDefinition> = {}): ScriptDefinition {
  return { name: 'Section', version: '1.0', protocol, config: { base_url: '', ...config }, actions: [], ...extra }
}

function change(element: HTMLInputElement | HTMLSelectElement, value: string) {
  act(() => {
    const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

function selectWithOption(value: string): HTMLSelectElement {
  const select = Array.from(container.querySelectorAll<HTMLSelectElement>('select')).find(candidate => Array.from(candidate.options).some(option => option.value === value))
  if (!select) throw new Error(`no select offers ${value}`)
  return select
}

function mount(value: ScriptDefinition) {
  const onUpdateField = vi.fn()
  act(() => root.render(
    <ThinkTimeRuntimeSection script={value} sectionIsActive={section => section === 'think'} onSelectSection={() => {}} onUpdateField={onUpdateField} />,
  ))
  return onUpdateField
}

describe('ThinkTimeRuntimeSection', () => {
  it('pairs the exponential type with the exponential distribution and drops it for another type', () => {
    const toExponential = mount(script('http', { think_time: { type: 'fixed', mean_ms: 1000 } }))
    change(selectWithOption('exponential'), 'exponential')
    expect(toExponential).toHaveBeenCalledWith('config.think_time', expect.objectContaining({ type: 'exponential', distribution: 'exponential', mean_ms: 1000 }))

    const toGaussian = mount(script('http', { think_time: { type: 'exponential', distribution: 'exponential', mean_ms: 1000 } }))
    change(selectWithOption('gaussian'), 'gaussian')
    const [, next] = toGaussian.mock.calls[toGaussian.mock.calls.length - 1]
    expect(next).toMatchObject({ type: 'gaussian' })
    expect(next).not.toHaveProperty('distribution')
  })

  it('reads a stored exponential distribution in any case as exponential think time with its cap base', () => {
    mount(script('http', { think_time: { type: 'gaussian', distribution: 'Exponential', mean_ms: 1000, min_ms: 200, max_ms: 3000 } }))
    expect(selectWithOption('exponential').value).toBe('exponential')
    const labels = Array.from(container.querySelectorAll('label > span')).map(span => span.textContent)
    expect(labels).toContain('Cap base (ms)')
    expect(labels).not.toContain('Standard deviation (ms)')
  })

  it('disables the settings while think time is ignored', () => {
    mount(script('http', { think_time: { type: 'fixed', ignore: true } }))
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Enable think time"]')!.checked).toBe(false)
    expect(container.querySelector<HTMLFieldSetElement>('fieldset')!.disabled).toBe(true)
  })

  it('edits think time in milliseconds, the unit every other surface uses, with a seconds hint', () => {
    const onUpdateField = mount(script('http', { think_time: { type: 'fixed', mean_ms: 3000 } }))
    const label = Array.from(container.querySelectorAll('label')).find(candidate => candidate.querySelector('span')?.textContent === 'Mean delay (ms)')!
    expect(label).toBeTruthy()
    const input = label.querySelector('input')!
    expect(input.value).toBe('3000')
    expect(label.querySelector('[data-duration-hint]')?.textContent).toBe('3 s')
    change(input, '4500')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.think_time', expect.objectContaining({ mean_ms: 4500 }))
    expect(Array.from(container.querySelectorAll('label > span')).map(span => span.textContent).filter(text => /\((s|seconds)\)$/.test(text ?? ''))).toEqual([])
  })
})

