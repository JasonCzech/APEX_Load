// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { KafkaRuntimeSection } from './KafkaRuntimeSection'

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

const script = (kafka: Record<string, unknown>): ScriptDefinition => ({
  name: 'Kafka script',
  version: '1.0.0',
  protocol: 'kafka',
  config: { base_url: '', kafka } as ScriptDefinition['config'],
  actions: [],
})

function renderSection(active: boolean, kafka: Record<string, unknown> = { brokers: ['broker-1:9092'] }) {
  const onUpdateField = vi.fn()
  act(() => root.render(
    <KafkaRuntimeSection script={script(kafka)} sectionIsActive={() => active} onSelectSection={vi.fn()} onUpdateField={onUpdateField} />,
  ))
  return onUpdateField
}

describe('KafkaRuntimeSection', () => {
  it('tells assistive technology whether the section is open, without reading out the chevron', () => {
    renderSection(false)
    const toggle = container.querySelector<HTMLButtonElement>('.section-toggle')!
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(toggle.querySelector('.chevron')?.getAttribute('aria-hidden')).toBe('true')
    renderSection(true)
    expect(container.querySelector('.section-toggle')?.getAttribute('aria-expanded')).toBe('true')
  })

  it('keeps the Remove action of the preserved-properties notice outside its status region', () => {
    const onUpdateField = renderSection(true, { brokers: ['broker-1:9092'], properties: { 'linger.ms': '5' } })
    const notice = container.querySelector('[data-testid="kafka-preserved-properties"]')!
    const status = notice.querySelector('[role="status"]')
    expect(status?.textContent).toContain('Preserved client properties')
    expect(status?.querySelector('button')).toBeNull()
    expect(notice.getAttribute('role')).toBeNull()
    const remove = Array.from(notice.querySelectorAll('button')).find(button => button.textContent === 'Remove preserved properties')!
    act(() => remove.click())
    expect(onUpdateField).toHaveBeenCalledWith('config.kafka', { brokers: ['broker-1:9092'] })
  })
})
