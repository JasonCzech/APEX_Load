// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ConnectionLinkTemplates from './ConnectionLinkTemplates'

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', () => ({ request: mocks.request }))

const PATH = '/projects/p/monitoring/connection-links/dynatrace/dt'
const WINDOW = 'https://dt.example.test/ui?from={from_utc}&to={to_utc}'
const ENTITY = 'https://dt.example.test/ui/entity/{entity_id}'

describe('ConnectionLinkTemplates', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    mocks.request.mockReset().mockResolvedValue({ revision: 3, settings: { window_template: WINDOW }, effective_trace_template: 'https://dt.example.test/trace/{trace_id}', effective_window_template: WINDOW })
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const open = async (kind: 'dynatrace' | 'elk' = 'dynatrace') => {
    await act(async () => { root.render(<ConnectionLinkTemplates projectId="p" kind={kind} connectionId="dt" name="Tenant" />) })
    await act(async () => {
      const details = container.querySelector('details')!
      details.open = true
      details.dispatchEvent(new Event('toggle'))
    })
  }
  const input = (label: string) => Array.from(container.querySelectorAll('label')).find(l => l.textContent!.startsWith(label))?.querySelector('input')
  const type = (label: string, value: string) => act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input(label)!, value)
    input(label)!.dispatchEvent(new Event('input', { bubbles: true }))
  })
  const button = (name: string) => Array.from(container.querySelectorAll('button')).find(b => b.textContent === name)!

  it('reads the templates only once opened, and shows a default as what is used', async () => {
    await act(async () => { root.render(<ConnectionLinkTemplates projectId="p" kind="dynatrace" connectionId="dt" name="Tenant" />) })
    expect(mocks.request).not.toHaveBeenCalled()
    await open()
    expect(mocks.request).toHaveBeenCalledWith(PATH, expect.anything())
    expect(input('Time window link')!.value).toBe(WINDOW)
    expect(input('Trace link')!.value).toBe('')
    expect(input('Trace link')!.placeholder).toBe('https://dt.example.test/trace/{trace_id}')
    expect(input('Entity link')!.placeholder).toBe('')
    expect(input('Kibana URL')).toBeUndefined()
    expect(button('Save link templates').disabled).toBe(true)
  })

  it('saves an entity template beside the others at the revision read', async () => {
    await open()
    mocks.request.mockResolvedValue({ revision: 4, settings: { window_template: WINDOW, entity_template: ENTITY } })
    await type('Entity link', ` ${ENTITY} `)
    await act(async () => button('Save link templates').click())
    const [path, init] = mocks.request.mock.lastCall!
    expect(path).toBe(PATH)
    expect(init.method).toBe('PUT')
    expect(JSON.parse(init.body)).toEqual({ revision: 3, ui_url: '', trace_template: '', window_template: WINDOW, entity_template: ENTITY })
    expect(container.textContent).toContain('Link templates saved.')
    expect(button('Save link templates').disabled).toBe(true)
  })

  it('says why a template was refused, and when another person changed them', async () => {
    await open('elk')
    expect(input('Kibana URL')).toBeDefined()
    await type('Entity link', 'https://elsewhere.example.test/{entity_id}')
    mocks.request.mockRejectedValueOnce(new Error('link host is not one of the connection\'s'))
    await act(async () => button('Save link templates').click())
    expect(container.querySelector('[role="alert"]')!.textContent).toBe('link host is not one of the connection\'s')
    expect(input('Entity link')!.value).toBe('https://elsewhere.example.test/{entity_id}')
    // Loading again would drop what was typed over one mistake in it.
    expect(button('Load again')).toBeUndefined()
    mocks.request.mockRejectedValueOnce(Object.assign(new Error('revision conflict or resource limit'), { status: 409 }))
    await act(async () => button('Save link templates').click())
    expect(container.querySelector('[role="alert"]')!.textContent).toBe('revision conflict or resource limit')
    expect(button('Load again')).toBeUndefined()
    mocks.request.mockRejectedValueOnce(Object.assign(new Error('conflict'), { status: 409 })).mockResolvedValue({ revision: 4, settings: {} })
    await act(async () => button('Save link templates').click())
    expect(container.querySelector('[role="alert"]')!.textContent).toContain('changed since they were loaded')
    expect(input('Entity link')!.value).toBe('https://elsewhere.example.test/{entity_id}')
    await act(async () => button('Load again').click())
    expect(input('Entity link')!.value).toBe('')
  })

  it('keeps what was typed while the section is closed', async () => {
    await open()
    await type('Entity link', ENTITY)
    for (const shown of [false, true]) {
      await act(async () => {
        const details = container.querySelector('details')!
        details.open = shown
        details.dispatchEvent(new Event('toggle'))
      })
    }
    expect(input('Entity link')!.value).toBe(ENTITY)
    expect(mocks.request).toHaveBeenCalledTimes(1)
  })

  it('offers to load again what could not be loaded', async () => {
    mocks.request.mockRejectedValueOnce(new Error('link settings unavailable'))
    await open()
    expect(container.querySelector('[role="alert"]')!.textContent).toBe('link settings unavailable')
    await act(async () => button('Load again').click())
    expect(input('Time window link')!.value).toBe(WINDOW)
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })
})
