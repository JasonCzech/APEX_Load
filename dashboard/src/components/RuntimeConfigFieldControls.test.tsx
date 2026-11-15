// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { RuntimeUnitHint } from './MillisecondsInput'
import { CheckboxField, IntegerField, LineListField, SelectField, TextField, UnsupportedStoredValue } from './RuntimeConfigFieldControls'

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

  it('announces an unsupported stored value without its Remove action inside the status region', () => {
    const onClear = vi.fn()
    act(() => root.render(<UnsupportedStoredValue label="Extractor type" path="config.java_http.extractor_type" value="regex" reason="The helper does not run it." onClear={onClear} />))
    const notice = container.querySelector('[data-unsupported-stored-value="config.java_http.extractor_type"]')!
    expect(notice.getAttribute('role')).toBeNull()
    const status = notice.querySelector('[role="status"]')
    expect(status?.textContent).toBe('Extractor type is set to regex. The helper does not run it.')
    expect(status?.querySelector('button')).toBeNull()
    act(() => notice.querySelector<HTMLButtonElement>('button')!.click())
    expect(onClear).toHaveBeenCalledTimes(1)
  })

  it('shows the readable byte hint beside a byte field, as import review does', () => {
    act(() => root.render(
      <IntegerField label="Max record size (bytes)" path="config.kafka.max_message_bytes" value={1048576} onChange={noop} />,
    ))
    expect(container.querySelector('[data-catalog-path="config.kafka.max_message_bytes"] [data-bytes-hint]')?.textContent).toBe('1 MiB')
  })

  it('picks the readable hint from the catalog unit of the path', () => {
    act(() => root.render(
      <>
        <span data-testid="bytes"><RuntimeUnitHint path="log.max_response_bytes" value={1048576} /></span>
        <span data-testid="ms"><RuntimeUnitHint path="config.http.request_timeout_ms" value="45000" /></span>
        <span data-testid="small"><RuntimeUnitHint path="log.max_response_bytes" value={512} /></span>
        <span data-testid="count"><RuntimeUnitHint path="config.http.max_meta_refresh" value={5000} /></span>
      </>,
    ))
    expect(container.querySelector('[data-testid="bytes"]')?.textContent).toBe('1 MiB')
    expect(container.querySelector('[data-testid="ms"]')?.textContent).toBe('45 s')
    expect(container.querySelector('[data-testid="small"]')?.textContent).toBe('')
    expect(container.querySelector('[data-testid="count"]')?.textContent).toBe('')
  })
})
