// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { CheckboxField, IntegerField, LineListField, SelectField, TextField } from './RuntimeConfigFieldControls'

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

const noop = () => {}

describe('runtime config field controls', () => {
  it('name a catalog path with its catalog label and unit, as the import review and scenario editor do', () => {
    act(() => root.render(
      <>
        <LineListField label="Bootstrap brokers" path="config.kafka.brokers" value={[]} onChange={noop} />
        <IntegerField label="Max record size (bytes)" path="config.kafka.max_message_bytes" value={undefined} onChange={noop} />
        <SelectField label="Wire format" path="config.java_http.codec" value={undefined} onChange={noop} />
        <TextField label="Future setting" path="config.future.setting" value="" onChange={noop} />
      </>,
    ))
    const labels = Array.from(container.querySelectorAll('label > span:first-child')).map(span => span.textContent)
    expect(labels).toEqual([
      'Bootstrap broker addresses',
      'Maximum record size (bytes)',
      'Java payload codec',
      'Future setting',
    ])
    expect(container.querySelector('select')?.getAttribute('aria-label')).toBe('Java payload codec')
  })

  it('keeps a caution beside an insecure option the catalog label replaces', () => {
    act(() => root.render(
      <CheckboxField label="Skip broker TLS verification" caution="Test brokers only: the broker certificate is not checked." path="config.kafka.tls.insecure_skip_verify" checked={false} onChange={noop} />,
    ))
    const label = container.querySelector('label[data-catalog-path="config.kafka.tls.insecure_skip_verify"]')
    expect(label?.querySelector('span')?.textContent).toBe('Skip Kafka TLS certificate verification')
    expect(label?.querySelector('[data-testid="runtime-field-caution"]')?.textContent).toBe('Test brokers only: the broker certificate is not checked.')
  })
})
