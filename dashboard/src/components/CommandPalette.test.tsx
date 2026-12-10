// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { CommandPalette } from './CommandPalette'
import type { RegisteredKeyboardShortcut } from '../hooks/KeyboardShortcutProvider'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const shortcuts: RegisteredKeyboardShortcut[] = [
  { id: 'nav.dashboard', sequence: 1, label: 'Open dashboard', keys: 'g d', group: 'Navigation', onTrigger: vi.fn() },
  { id: 'run.start', sequence: 2, label: 'Start run', keys: 'mod+enter', group: 'Test Run', onTrigger: vi.fn() },
]

describe('CommandPalette accessibility', () => {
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
    vi.clearAllMocks()
  })

  it('exposes combobox, listbox, and active-option relationships', () => {
    act(() => root.render(<CommandPalette shortcuts={shortcuts} onClose={vi.fn()} />))

    const input = container.querySelector<HTMLInputElement>('[role="combobox"]')
    const options = Array.from(container.querySelectorAll<HTMLElement>('[role="option"]'))
    expect(input?.getAttribute('aria-controls')).toBe('command-palette-list')
    expect(input?.getAttribute('aria-expanded')).toBe('true')
    expect(options).toHaveLength(2)
    expect(input?.getAttribute('aria-activedescendant')).toBe(options[0].id)
    expect(options[0].getAttribute('aria-selected')).toBe('true')

    act(() => input?.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true })))

    expect(input?.getAttribute('aria-activedescendant')).toBe(options[1].id)
    expect(options[1].getAttribute('aria-selected')).toBe('true')
  })

  it('removes aria-activedescendant when no command matches', () => {
    act(() => root.render(<CommandPalette shortcuts={shortcuts} onClose={vi.fn()} />))
    const input = container.querySelector<HTMLInputElement>('[role="combobox"]')
    if (!input) throw new Error('command search input not found')

    act(() => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(input, 'missing command')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })

    expect(input.hasAttribute('aria-activedescendant')).toBe(false)
    expect(container.querySelector('[role="status"]')?.textContent).toContain('No matching commands')
  })

  it('honors dynamic isDisabled when listing and executing commands (including deferred setTimeout tick)', async () => {
    let dynamicRunDisabled = false
    const onDynamicRun = vi.fn()
    const onHiddenByDynamic = vi.fn()
    const onEnabledOverride = vi.fn()
    const onClose = vi.fn()
    const dynamicShortcuts: RegisteredKeyboardShortcut[] = [
      {
        id: 'script.debug.run',
        sequence: 1,
        label: 'A Run debugger',
        keys: 'F5',
        disabled: false,
        isDisabled: () => dynamicRunDisabled,
        onTrigger: onDynamicRun,
      },
      {
        id: 'script.debug.step',
        sequence: 2,
        label: 'B Step debugger',
        keys: 'F10',
        disabled: false,
        isDisabled: () => true,
        onTrigger: onHiddenByDynamic,
      },
      {
        id: 'script.save',
        sequence: 3,
        label: 'C Save script',
        keys: 'Cmd/Ctrl+S',
        disabled: true,
        isDisabled: () => false,
        onTrigger: onEnabledOverride,
      },
    ]

    act(() => root.render(<CommandPalette shortcuts={dynamicShortcuts} onClose={onClose} />))

    const options = Array.from(container.querySelectorAll<HTMLElement>('[role="option"]'))
    expect(options.map(option => option.querySelector('.command-palette-item-label')?.textContent)).toEqual([
      'A Run debugger',
      'C Save script',
    ])

    const input = container.querySelector<HTMLInputElement>('[role="combobox"]')!
    // Flip dynamicRunDisabled before Enter: neither onClose nor onDynamicRun should fire
    dynamicRunDisabled = true
    act(() => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    })
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    expect(onClose).not.toHaveBeenCalled()
    expect(onDynamicRun).not.toHaveBeenCalled()

    // Re-enable at Enter time, then flip dynamicRunDisabled during the setTimeout(0) unmount tick:
    dynamicRunDisabled = false
    act(() => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    })
    expect(onClose).toHaveBeenCalledTimes(1)
    dynamicRunDisabled = true
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    expect(onDynamicRun).not.toHaveBeenCalled()
    expect(onHiddenByDynamic).not.toHaveBeenCalled()

    // Confirm disabled:true + isDisabled:()=>false executes normally when selected, and duplicate Enter/mousedown before unmount cannot queue a second trigger:
    const secondInstanceClose = vi.fn()
    act(() => root.render(<CommandPalette key="second-palette" shortcuts={dynamicShortcuts} onClose={secondInstanceClose} />))
    const secondInput = container.querySelector<HTMLInputElement>('[role="combobox"]')!
    const saveOption = Array.from(container.querySelectorAll<HTMLElement>('[role="option"]'))
      .find(option => option.textContent?.includes('C Save script'))!
    act(() => {
      saveOption.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
      secondInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    })
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    expect(secondInstanceClose).toHaveBeenCalledTimes(1)
    expect(onEnabledOverride).toHaveBeenCalledTimes(1)
  })
})
