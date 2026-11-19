// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { type SelectedSettingTarget } from './settingsHelpCatalog'
import { useSettingFieldSelection } from './useSettingFieldSelection'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('useSettingFieldSelection', () => {
  let host: HTMLDivElement
  let outsideButton: HTMLButtonElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    outsideButton = document.createElement('button')
    outsideButton.type = 'button'
    outsideButton.dataset.settingField = 'ai_agent.enabled'
    document.body.append(host, outsideButton)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => root.unmount())
    host.remove()
    outsideButton.remove()
  })

  it('lets React root handle controlled checkbox clicks before updating field selection', () => {
    const selectedCalls: SelectedSettingTarget[] = []

    function ControlledCheckboxHarness() {
      const [enabled, setEnabled] = useState(false)
      // Deliberately allocate a new object on every callback invocation to prove
      // document-level listener ordering prevents React from resetting checked
      // mid-bubble before #root sees the click event.
      const [, setSelected] = useState<SelectedSettingTarget | null>(null)
      const { callbackRef } = useSettingFieldSelection(target => {
        selectedCalls.push(target)
        setSelected({ ...target })
      })

      return (
        <div ref={callbackRef} className="settings-main">
          <div data-setting-field="ai_agent.enabled">
            <label>
              <input
                type="checkbox"
                aria-label="Enable AI agent"
                checked={enabled}
                onChange={event => setEnabled(event.target.checked)}
              />
              <span>Enabled</span>
            </label>
          </div>
          <span data-testid="enabled-state">{enabled ? 'on' : 'off'}</span>
        </div>
      )
    }

    act(() => {
      root.render(<ControlledCheckboxHarness />)
    })

    const checkbox = host.querySelector<HTMLInputElement>('input[type="checkbox"]')!
    expect(checkbox.checked).toBe(false)

    act(() => {
      checkbox.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      checkbox.click()
    })

    expect(checkbox.checked).toBe(true)
    expect(host.querySelector('[data-testid="enabled-state"]')?.textContent).toBe('on')
    expect(selectedCalls.length).toBeGreaterThanOrEqual(1)
    expect(selectedCalls.every(item => item.key === 'ai_agent.enabled')).toBe(true)

    // Events outside the .settings-main subtree must be ignored.
    const countBeforeOutside = selectedCalls.length
    act(() => {
      outsideButton.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      outsideButton.click()
    })
    expect(selectedCalls).toHaveLength(countBeforeOutside)
  })

  it('removes ownerDocument listeners when unmounted', () => {
    const spy = vi.fn()
    function UnmountHarness() {
      const { callbackRef } = useSettingFieldSelection(spy)
      return (
        <div ref={callbackRef} className="settings-main">
          <div data-setting-field="ai_agent.enabled">
            <input type="text" aria-label="Tracked" />
          </div>
        </div>
      )
    }

    act(() => {
      root.render(<UnmountHarness />)
    })
    const input = host.querySelector<HTMLInputElement>('input')!
    const strayParent = document.createElement('div')
    act(() => {
      root.unmount()
    })
    strayParent.append(input)
    document.body.append(strayParent)
    input.click()
    strayParent.remove()
    expect(spy).not.toHaveBeenCalled()
  })

  it('delegates target resolution to a custom 3rd resolveTarget callback when supplied', () => {
    const selected: SelectedSettingTarget[] = []
    const customResolver = vi.fn((target: EventTarget | null) => {
      if (!(target instanceof HTMLElement)) return null
      const attr = target.closest<HTMLElement>('[data-custom-key]')?.dataset.customKey
      return attr ? { key: attr } : null
    })

    function CustomResolverHarness() {
      const { callbackRef } = useSettingFieldSelection(
        target => selected.push(target),
        'p0',
        customResolver,
      )
      return (
        <div ref={callbackRef}>
          <div data-custom-key="access.users.filters">
            <input aria-label="Custom field" />
          </div>
        </div>
      )
    }

    act(() => {
      root.render(<CustomResolverHarness />)
    })

    const input = host.querySelector<HTMLInputElement>('input')!
    act(() => {
      input.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })

    expect(customResolver).toHaveBeenCalledWith(input, 'p0')
    expect(selected).toContainEqual({ key: 'access.users.filters' })
  })
})
