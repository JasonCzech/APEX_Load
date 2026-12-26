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

  const toggle = (shown: boolean) => act(async () => {
    const details = container.querySelector('details')!
    details.open = shown
    details.dispatchEvent(new Event('toggle'))
  })
  const open = async (kind: 'dynatrace' | 'elk' = 'dynatrace') => {
    await act(async () => { root.render(<ConnectionLinkTemplates projectId="p" kind={kind} connectionId="dt" name="Tenant" />) })
    await toggle(true)
  }
  const input = (label: string) => Array.from(container.querySelectorAll('label')).find(l => l.textContent!.startsWith(label))?.querySelector('input')
  const type = (label: string, value: string) => act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input(label)!, value)
    input(label)!.dispatchEvent(new Event('input', { bubbles: true }))
  })
  const button = (name: string) => Array.from(container.querySelectorAll('button')).find(b => b.textContent === name)!

  it('says on the closed section that the saved templates no longer fit, until they do', async () => {
    const saved = { revision: 3, settings: { entity_template: ENTITY } }
    mocks.request.mockResolvedValue({ ...saved, problem: "entity_template: link must point at its connection's own host" })
    await act(async () => { root.render(<ConnectionLinkTemplates projectId="p" kind="dynatrace" connectionId="dt" name="Tenant" revision={1} />) })
    expect(container.querySelector('summary')!.textContent).toBe('Link templates of Tenant: some no longer fit the connection')
    expect(container.textContent).toContain('Reports lack the links of those templates until they are fixed.')
    await toggle(true)
    mocks.request.mockResolvedValue({ ...saved, revision: 4 })
    await type('Entity link', 'https://new.example.test/{entity_id}')
    await act(async () => button('Save link templates').click())
    expect(container.querySelector('summary')!.textContent).toBe('Link templates of Tenant')
    await toggle(false)
    // The connection's hosts changed under them.
    mocks.request.mockResolvedValue({ ...saved, revision: 4, problem: 'entity_template: no such host' })
    await act(async () => { root.render(<ConnectionLinkTemplates projectId="p" kind="dynatrace" connectionId="dt" name="Tenant" revision={2} />) })
    expect(container.querySelector('summary')!.textContent).toContain('no longer fit the connection')
  })

  it('shows a default as what is used a default as what is used', async () => {
    await act(async () => { root.render(<ConnectionLinkTemplates projectId="p" kind="dynatrace" connectionId="dt" name="Tenant" />) })
    expect(container.querySelector('input')).toBeNull()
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

  it('marks and focuses the template a refusal names', async () => {
    await open()
    await type('Entity link', 'https://elsewhere.example.test/{entity_id}')
    mocks.request.mockRejectedValueOnce(new Error("entity_template: link must point at its connection's own host"))
    await act(async () => button('Save link templates').click())
    const alert = container.querySelector('[role="alert"]')!
    expect(alert.textContent).toBe("Entity link: link must point at its connection's own host")
    expect(input('Entity link')!.getAttribute('aria-invalid')).toBe('true')
    expect(input('Entity link')!.getAttribute('aria-describedby')).toBe(alert.id)
    expect(document.activeElement).toBe(input('Entity link'))
    expect(input('Trace link')!.hasAttribute('aria-invalid')).toBe(false)
    await type('Entity link', ENTITY)
    expect(input('Entity link')!.hasAttribute('aria-invalid')).toBe(false)
  })

  it('says when saved templates no longer fit the connection', async () => {
    mocks.request.mockResolvedValue({ revision: 3, settings: { window_template: WINDOW }, problem: "window_template: link must point at its connection's own host" })
    await open()
    expect(container.querySelector('[role="note"]')!.textContent).toContain("A template no longer fits the connection, so reports lack its links until it is fixed. Time window link: link must point at its connection's own host")
    expect(input('Time window link')!.getAttribute('aria-invalid')).toBe('true')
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
    await toggle(false)
    await toggle(true)
    expect(input('Entity link')!.value).toBe(ENTITY)
    // Once for the card, and once opened.
    expect(mocks.request).toHaveBeenCalledTimes(2)
  })

  it('reads the templates again when it is reopened with nothing typed', async () => {
    await open()
    mocks.request.mockResolvedValue({ revision: 5, settings: { entity_template: ENTITY }, effective_trace_template: 'https://moved.example.test/trace/{trace_id}' })
    await toggle(false)
    // Once for the card, and once opened.
    expect(mocks.request).toHaveBeenCalledTimes(2)
    await toggle(true)
    expect(input('Trace link')!.placeholder).toBe('https://moved.example.test/trace/{trace_id}')
    expect(input('Entity link')!.value).toBe(ENTITY)
    await type('Trace link', 'https://moved.example.test/t/{trace_id}')
    await act(async () => button('Save link templates').click())
    expect(JSON.parse(mocks.request.mock.lastCall![1].body).revision).toBe(5)
  })

  it('reads them again when the connection is changed while it is open', async () => {
    await open()
    mocks.request.mockResolvedValue({ revision: 3, settings: {}, effective_trace_template: 'https://moved.example.test/trace/{trace_id}' })
    await act(async () => { root.render(<ConnectionLinkTemplates projectId="p" kind="dynatrace" connectionId="dt" name="Tenant" revision={2} />) })
    expect(input('Trace link')!.placeholder).toBe('https://moved.example.test/trace/{trace_id}')
  })

  it('does not replace what is typed while it reads again', async () => {
    await open()
    await toggle(false)
    let answer: (read: unknown) => void = () => undefined
    mocks.request.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    await toggle(true)
    await type('Entity link', ENTITY)
    await act(async () => answer({ revision: 5, settings: {} }))
    expect(input('Entity link')!.value).toBe(ENTITY)
    expect(input('Time window link')!.value).toBe(WINDOW)
  })

  const conflict = async () => {
    await open()
    await type('Entity link', ENTITY)
    mocks.request.mockRejectedValueOnce(Object.assign(new Error('conflict'), { status: 409 })).mockResolvedValueOnce({ revision: 4, settings: {} })
    await act(async () => button('Save link templates').click())
    mocks.request.mockReturnValueOnce(new Promise(() => undefined)).mockResolvedValue({ revision: 4, settings: {} })
    await act(async () => button('Load again').click())
  }

  it('loads again when the section was closed before the answer', async () => {
    await conflict()
    await toggle(false)
    await toggle(true)
    expect(input('Entity link')!.value).toBe('')
    await type('Entity link', ENTITY)
    await toggle(false)
    await toggle(true)
    expect(input('Entity link')!.value).toBe(ENTITY)
    await act(async () => button('Save link templates').click())
    expect(JSON.parse(mocks.request.mock.lastCall![1].body).revision).toBe(4)
  })

  it('does not load again over what is typed after a save took its place', async () => {
    await conflict()
    await act(async () => button('Save link templates').click())
    await type('Entity link', `${ENTITY}?tab=1`)
    await toggle(false)
    await toggle(true)
    expect(input('Entity link')!.value).toBe(`${ENTITY}?tab=1`)
  })

  it('offers to load again what could not be loaded', async () => {
    mocks.request.mockRejectedValueOnce(new Error('link settings unavailable'))
    mocks.request.mockRejectedValueOnce(new Error('link settings unavailable'))
    await open()
    expect(container.querySelector('[role="alert"]')!.textContent).toBe('link settings unavailable')
    await act(async () => button('Load again').click())
    expect(input('Time window link')!.value).toBe(WINDOW)
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })
})
