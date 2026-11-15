// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { PacingRuntimeSection, RunLogicRuntimeSection } from './ScriptRuntimeSettingsRunLogicPacingSections'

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

describe('PacingRuntimeSection', () => {
  it('writes the pacing mode and keeps the rest of the pacing block', () => {
    const onUpdateField = vi.fn()
    act(() => root.render(
      <PacingRuntimeSection script={script('http', { pacing: { type: 'none', tps: 5 } })} sectionIsActive={section => section === 'pacing'} onSelectSection={() => {}} onUpdateField={onUpdateField} />,
    ))
    change(selectWithOption('fixed_delay'), 'fixed_delay')
    expect(onUpdateField).toHaveBeenCalledWith('config.pacing', { type: 'fixed_delay', tps: 5 })
  })

  it('locks the mode to TPS for an open workload', () => {
    act(() => root.render(
      <PacingRuntimeSection script={script('http', { run_logic: { workload_model: 'open' }, pacing: { type: 'tps', tps: 2 } })} sectionIsActive={() => true} onSelectSection={() => {}} onUpdateField={() => {}} />,
    ))
    expect(selectWithOption('fixed_delay').disabled).toBe(true)
  })
})

describe('RunLogicRuntimeSection', () => {
  it('moves pacing to TPS when the workload model becomes open', () => {
    const onUpdateField = vi.fn()
    act(() => root.render(
      <RunLogicRuntimeSection script={script('http', { pacing: { type: 'fixed_delay', delay_ms: 500 } })} sectionIsActive={section => section === 'runlogic'} onSelectSection={() => {}} onUpdateField={onUpdateField} />,
    ))
    change(selectWithOption('open'), 'open')
    expect(onUpdateField).toHaveBeenCalledWith('config', expect.objectContaining({
      run_logic: expect.objectContaining({ workload_model: 'open' }),
      pacing: expect.objectContaining({ type: 'tps', tps: 1 }),
    }))
  })
})
