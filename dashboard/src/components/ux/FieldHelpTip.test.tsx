// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import FieldHelpTip from './FieldHelpTip'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('FieldHelpTip', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.useFakeTimers()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    vi.useRealTimers()
  })

  it('opens on hover without stealing focus, stays open while hovering panel, and dismisses on Escape', () => {
    act(() => {
      root.render(
        <div className="field-label-with-help">
          <label htmlFor="field-1">Transaction</label>
          <FieldHelpTip label="About transaction" title="Transaction wrapping">
            <p>Timed and aggregated; SLAs attach to this name.</p>
          </FieldHelpTip>
          <input id="field-1" />
        </div>,
      )
    })

    const label = container.querySelector('label')!
    expect(label.textContent).toBe('Transaction')
    const trigger = container.querySelector<HTMLButtonElement>('button[aria-label="About transaction"]')!
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    // Hover trigger -> opens without stealing focus
    const input = container.querySelector('input')!
    input.focus()
    act(() => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    expect(document.activeElement).toBe(input)
    const panel = document.body.querySelector<HTMLElement>('[role="tooltip"]')!
    expect(panel).not.toBeNull()
    expect(panel.textContent).toContain('Transaction wrapping')
    expect(panel.textContent).toContain('Timed and aggregated')
    expect(trigger.getAttribute('aria-expanded')).toBe('true')

    // Move pointer from trigger into tooltip panel -> stays open past hide grace timer
    act(() => {
      trigger.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }))
      panel.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    act(() => {
      vi.advanceTimersByTime(300)
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()

    // Escape dismisses without moving focus
    act(() => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()
    expect(document.activeElement).toBe(input)
  })

  it('opens on keyboard focus and pins open on click after hover without immediately closing', () => {
    act(() => {
      root.render(
        <FieldHelpTip label="About HTTP version">
          <p>Captured versions are observations from the source.</p>
        </FieldHelpTip>,
      )
    })
    const trigger = container.querySelector<HTMLButtonElement>('button[aria-label="About HTTP version"]')!

    // Keyboard focus opens tooltip without moving focus away from trigger
    act(() => {
      trigger.focus()
    })
    expect(document.activeElement).toBe(trigger)
    expect(document.body.querySelector('[role="tooltip"]')?.textContent).toContain('Captured versions are observations')

    act(() => {
      trigger.blur()
    })
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    // Hover then click -> pins open rather than toggling closed on first click
    act(() => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()
    act(() => {
      trigger.click()
      trigger.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }))
      vi.advanceTimersByTime(300)
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()

    // Outside pointerdown unpins and closes
    act(() => {
      document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    })
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()
  })

  it('closes on repeat browser click sequence, background click while focused, and non-tabpanel ancestor hiding', async () => {
    let toggleHidden!: (hidden: boolean) => void
    function Harness() {
      const [hidden, setHidden] = useState(false)
      toggleHidden = setHidden
      return (
        <div hidden={hidden} data-testid="non-tabpanel-wrapper">
          <FieldHelpTip label="About repeat click">
            <p>Help copy</p>
          </FieldHelpTip>
        </div>
      )
    }
    act(() => {
      root.render(<Harness />)
    })
    const trigger = container.querySelector<HTMLButtonElement>('button[aria-label="About repeat click"]')!

    // Real browser click sequence (pointerdown -> focus -> click) opens on first click and closes on second click
    act(() => {
      trigger.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
      trigger.focus()
      trigger.click()
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()

    act(() => {
      trigger.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
      trigger.click()
    })
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    // Non-focusable background pointerdown while trigger is keyboard-focused closes tooltip
    act(() => {
      trigger.blur()
      trigger.focus()
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()
    act(() => {
      document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    })
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    // Hiding a non-tabpanel ancestor (`authorOverview` div[hidden]) dismisses pinned tooltip
    act(() => {
      trigger.click()
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()
    await act(async () => {
      toggleHidden(true)
      await Promise.resolve()
    })
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    // Drag-off cancel (pointerdown on trigger + pointerup outside) must not suppress subsequent keyboard focus
    await act(async () => {
      toggleHidden(false)
      await Promise.resolve()
    })
    act(() => {
      trigger.blur()
      trigger.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
      document.body.dispatchEvent(new PointerEvent('pointerup', { bubbles: true }))
      trigger.focus()
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()

    // Window resize event (target is window, not a Node) must not throw and should reposition safely
    expect(() => {
      act(() => {
        window.dispatchEvent(new Event('resize'))
      })
    }).not.toThrow()
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()

    // Non-primary pointerdown (button: 2 context menu) must not suppress subsequent keyboard focus
    act(() => {
      document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
      trigger.blur()
      trigger.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 2 }))
      trigger.focus()
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()

    // Under --dashboard-zoom: 2, minimum viewport margin scales by 1/zoom (8px / 2 = 4px)
    document.documentElement.style.setProperty('--dashboard-zoom', '2')
    const triggerSpy = vi.spyOn(trigger, 'getBoundingClientRect').mockReturnValue({
      left: 0, right: 20, top: 10, bottom: 30, width: 20, height: 20, x: 0, y: 10, toJSON: () => ({}),
    } as DOMRect)
    try {
      act(() => {
        trigger.blur()
      })
      act(() => {
        trigger.focus()
      })
      const panel = document.body.querySelector<HTMLElement>('[role="tooltip"]')!
      expect(panel.style.left).toBe('4px')
    } finally {
      triggerSpy.mockRestore()
      document.documentElement.style.removeProperty('--dashboard-zoom')
    }
  })

  it('dismisses pinned tooltip when an ancestor becomes inert and lets Escape reach foreground dialogs', () => {
    const ancestor = document.createElement('div')
    document.body.appendChild(ancestor)
    try {
      const root = createRoot(ancestor)
      act(() => {
        root.render(
          <FieldHelpTip label="Help">
            <p>Helpful guidance.</p>
          </FieldHelpTip>,
        )
      })
      const trigger = ancestor.querySelector('button')!
      act(() => {
        trigger.click()
      })
      expect(trigger.getAttribute('aria-expanded')).toBe('true')

      // Simulate a modal dialog marking background ancestors inert via useModalDialog
      const foregroundEscapeSpy = vi.fn()
      document.addEventListener('keydown', foregroundEscapeSpy, true)
      try {
        act(() => {
          ancestor.setAttribute('inert', '')
          document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
        })
        expect(trigger.getAttribute('aria-expanded')).toBe('false')
        expect(foregroundEscapeSpy).toHaveBeenCalledTimes(1)
      } finally {
        document.removeEventListener('keydown', foregroundEscapeSpy, true)
      }
      act(() => {
        root.unmount()
      })
    } finally {
      ancestor.remove()
    }
  })

  it('stays open when clicking or selecting inside the panel after opening via keyboard focus', () => {
    act(() => {
      root.render(
        <FieldHelpTip label="Help">
          <p>Selectable guidance text.</p>
        </FieldHelpTip>,
      )
    })
    const trigger = container.querySelector<HTMLButtonElement>('button[aria-label="Help"]')!
    act(() => {
      trigger.focus()
    })
    const panel = document.body.querySelector<HTMLElement>('[role="tooltip"]')!
    expect(panel).not.toBeNull()

    // Moving cursor onto panel and pressing pointer down causes button blur; panel must stay open
    act(() => {
      panel.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
      trigger.blur()
      window.dispatchEvent(new PointerEvent('pointerup', { bubbles: true }))
    })
    expect(document.body.querySelector('[role="tooltip"]')).not.toBeNull()

    // Clicking outside closes it cleanly
    act(() => {
      document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    })
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()
  })
})
