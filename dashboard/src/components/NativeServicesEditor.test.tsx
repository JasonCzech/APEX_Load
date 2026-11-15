// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import NativeServicesEditor from './NativeServicesEditor'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
})

describe('NativeServicesEditor', () => {
  it('filters to a single alias and preserves declarations for other aliases when edited', async () => {
    const onChange = vi.fn()
    const onOpenRuntimeSettings = vi.fn()
    const declarations = [
      { alias: 'other', operations: ['read'] as const },
      { alias: 'work', operations: ['pop'] as const },
    ]

    await act(async () => root.render(
      <NativeServicesEditor
        alias="work"
        declarations={declarations.map(d => ({ ...d, operations: [...d.operations] }))}
        onChange={onChange}
        onOpenRuntimeSettings={onOpenRuntimeSettings}
      />,
    ))

    const section = container.querySelector('section')
    expect(section?.getAttribute('aria-label')).toBe('Native code access to work')
    const fieldsets = container.querySelectorAll('fieldset')
    expect(fieldsets).toHaveLength(1)
    expect(container.querySelector('input[value="work"]')).toBeNull()
    expect(fieldsets[0].querySelector('p')?.textContent).toBe('Alias work')
    expect(container.textContent).not.toContain('Native Java examples')

    const ackCheckbox = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.trim() === 'ack')
      ?.querySelector('input') as HTMLInputElement
    await act(async () => ackCheckbox.click())

    expect(onChange).toHaveBeenCalledWith([
      { alias: 'other', operations: ['read'] },
      { alias: 'work', operations: ['pop', 'ack'] },
    ])

    const openBtn = Array.from(container.querySelectorAll('button'))
      .find(btn => btn.textContent === 'Open in Runtime settings') as HTMLButtonElement
    await act(async () => openBtn.click())
    expect(onOpenRuntimeSettings).toHaveBeenCalledOnce()
  })

  it('adds a declaration prefilled with the scoped alias and supports Open in Data and parameters in full mode', async () => {
    const onChange = vi.fn()
    const onOpenAlias = vi.fn()

    await act(async () => root.render(
      <NativeServicesEditor
        alias="orders"
        declarations={[{ alias: 'work', operations: ['pop'] }]}
        onChange={onChange}
      />,
    ))

    expect(container.textContent).toContain('Native Java or host JavaScript does not use this alias.')

    const addBtn = Array.from(container.querySelectorAll('button'))
      .find(btn => btn.textContent === 'Add live-table declaration') as HTMLButtonElement
    await act(async () => addBtn.click())
    expect(onChange).toHaveBeenCalledWith([
      { alias: 'work', operations: ['pop'] },
      { alias: 'orders', operations: [] },
    ])

    await act(async () => root.render(
      <NativeServicesEditor
        declarations={[{ alias: 'work', operations: ['pop'] }, { alias: '', operations: [] }]}
        onChange={onChange}
        onOpenAlias={onOpenAlias}
      />,
    ))

    const openBtns = Array.from(container.querySelectorAll('button'))
      .filter(btn => btn.textContent === 'Open in Data and parameters') as HTMLButtonElement[]
    expect(openBtns).toHaveLength(1)
    await act(async () => openBtns[0].click())
    expect(onOpenAlias).toHaveBeenCalledWith('work')
  })

  it('disables editing when disabled is true', async () => {
    await act(async () => root.render(
      <NativeServicesEditor
        alias="work"
        disabled
        declarations={[{ alias: 'work', operations: ['pop'] }]}
        onChange={vi.fn()}
      />,
    ))

    expect((container.querySelector('fieldset') as HTMLFieldSetElement).disabled).toBe(true)
    const addBtn = Array.from(container.querySelectorAll('button'))
      .find(btn => btn.textContent === 'Add live-table declaration') as HTMLButtonElement
    expect(addBtn.disabled).toBe(true)
  })
})
