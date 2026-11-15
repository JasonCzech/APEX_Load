// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { DraftTextInput } from './RuntimeDraftTextInput'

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

function change(element: HTMLInputElement | HTMLSelectElement, value: string) {
  act(() => {
    const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

describe('DraftTextInput', () => {
  it('keeps a typed trailing separator while the text still parses to the stored value', () => {
    const onCommit = vi.fn()
    const normalize = (raw: string) => raw.split(',').map(part => part.trim()).filter(Boolean).join(', ')
    act(() => root.render(<DraftTextInput aria-label="Codes" value="500" normalize={normalize} onCommit={onCommit} />))
    const input = container.querySelector<HTMLInputElement>('input')!
    change(input, '500,')
    expect(onCommit).toHaveBeenCalledWith('500,')
    expect(input.value).toBe('500,')
    act(() => input.dispatchEvent(new FocusEvent('focusout', { bubbles: true })))
    expect(input.value).toBe('500')
  })
})
