// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ImportAllocationPreview from './ImportAllocationPreview'
import type { ScriptDefinition } from '../types/scripts'

const apiMock = vi.hoisted(() => ({
  request: vi.fn(),
}))

vi.mock('../hooks/apiClient', () => ({
  request: apiMock.request,
}))

function setNativeInputValue(input: HTMLInputElement, value: string) {
  const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
  descriptor?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

function baseScript(parameters: ScriptDefinition['parameters'] = []): ScriptDefinition {
  return {
    name: 'Allocation draft',
    version: '1',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    data_sources: [
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n2\n3\n4\n5\n' },
    ],
    parameters,
    actions: [{ name: 'Call', type: 'request', method: 'GET', target: '/users' }],
  }
}

describe('ImportAllocationPreview', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.request.mockReset()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('says there is nothing to allocate without unique parameters', async () => {
    const script = baseScript([
      { name: 'user', type: 'file', data_source: 'users', column: 'id', selection: 'sequential' },
    ])
    await act(async () => root.render(<ImportAllocationPreview script={script} />))
    expect(container.textContent).toContain('No parameters reserve unique rows, so there is nothing to allocate.')
    expect(container.querySelector('button')).toBeNull()
  })

  it('posts the planned run and shows the row range', async () => {
    const script = baseScript([
      { name: 'user', type: 'file', data_source: 'users', column: 'id', selection: 'unique', block_size: 2, start_row: 1 },
    ])
    apiMock.request.mockResolvedValue({
      allocation: [{ name: 'user', rows: 5, block_size: 2, population: 2 }],
    })

    await act(async () => root.render(<ImportAllocationPreview script={script} />))
    const button = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Preview allocation') as HTMLButtonElement
    expect(button).toBeDefined()
    await act(async () => button.click())

    expect(apiMock.request).toHaveBeenCalledWith(
      '/dsl/parameter-allocation-preview',
      expect.objectContaining({ method: 'POST' }),
    )
    const sent = JSON.parse(apiMock.request.mock.calls[0][1].body as string)
    expect(sent).toMatchObject({ vusers: 2, iterations: 0 })

    expect(container.textContent).toContain('1–2')
    const cells = Array.from(container.querySelectorAll('tbody td')).map(cell => cell.textContent)
    expect(cells).toEqual(['5', '2', '1', '1–2'])

    const ordinalLabel = Array.from(container.querySelectorAll('label')).find(label =>
      label.textContent?.includes('Inspect VUser ordinal'),
    )
    const ordinalInput = ordinalLabel?.querySelector('input') as HTMLInputElement
    await act(async () => setNativeInputValue(ordinalInput, '2'))
    expect(container.textContent).toContain('3–4')
  })

  it('shows the server message on failure', async () => {
    const script = baseScript([
      { name: 'user', type: 'file', data_source: 'users', column: 'id', selection: 'unique', block_size: 2 },
    ])
    apiMock.request.mockRejectedValue(new Error('Allocation preview requires embedded data rows.'))

    await act(async () => root.render(<ImportAllocationPreview script={script} />))
    const button = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Preview allocation') as HTMLButtonElement
    await act(async () => button.click())

    const alert = container.querySelector('[role="alert"]')
    expect(alert?.textContent).toContain('Allocation preview requires embedded data rows.')
  })

  it('preserves zero and negative counter start offsets in the VUser range preview', async () => {
    const script = baseScript([
      { name: 'seq', type: 'counter', start: 0, step: 1, selection: 'unique', block_size: 10 },
    ])
    apiMock.request.mockResolvedValue({
      allocation: [{ name: 'seq', rows: 0, block_size: 10, population: 2 }],
    })

    await act(async () => root.render(<ImportAllocationPreview script={script} />))
    const button = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent === 'Preview allocation') as HTMLButtonElement
    await act(async () => button.click())

    expect(container.textContent).toContain('0–9')

    const ordinalLabel = Array.from(container.querySelectorAll('label')).find(label =>
      label.textContent?.includes('Inspect VUser ordinal'),
    )
    const ordinalInput = ordinalLabel?.querySelector('input') as HTMLInputElement
    await act(async () => setNativeInputValue(ordinalInput, '2'))
    expect(container.textContent).toContain('10–19')
  })
})
