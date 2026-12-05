// @vitest-environment jsdom
import { act, useRef } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useModalDialog } from '../hooks/useModalDialog'
import AddDatasetMenu from './AddDatasetMenu'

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
const button = (label: string) => Array.from(document.querySelectorAll('button')).find(candidate => candidate.textContent?.trim() === label) as HTMLButtonElement | undefined

describe('AddDatasetMenu', () => {
  it('offers a live table as a third way', async () => {
    const onLinkLiveTable = vi.fn()
    await act(async () => root.render(<AddDatasetMenu onNew={vi.fn()} onLink={vi.fn()} onLinkLiveTable={onLinkLiveTable} />))
    await act(async () => button('Add dataset')!.click())
    const items = Array.from(document.querySelectorAll('[role="menuitem"]')).map(item => item.textContent)
    expect(items).toEqual(['New dataset in this script', 'Link a data pool…', 'Link a live table…'])
    await act(async () => { (document.querySelectorAll('[role="menuitem"]')[2] as HTMLElement).click() })
    expect(onLinkLiveTable).toHaveBeenCalled()
  })

  it('is a live table button when that is the only way offered', async () => {
    const onLinkLiveTable = vi.fn()
    await act(async () => root.render(<AddDatasetMenu onLinkLiveTable={onLinkLiveTable} />))
    await act(async () => button('Link a live table…')!.click())
    expect(onLinkLiveTable).toHaveBeenCalled()
  })

  it('offers a new dataset in the script or a link to a data pool', async () => {
    const onNew = vi.fn()
    const onLink = vi.fn()
    await act(async () => root.render(<AddDatasetMenu onNew={onNew} onLink={onLink} />))
    const trigger = button('Add dataset')!
    expect(trigger.getAttribute('aria-haspopup')).toBe('menu')
    await act(async () => trigger.click())
    expect(trigger.getAttribute('aria-expanded')).toBe('true')
    const items = Array.from(document.querySelectorAll('[role="menuitem"]')).map(item => item.textContent)
    expect(items).toEqual(['New dataset in this script', 'Link a data pool…'])
    await act(async () => { (document.querySelectorAll('[role="menuitem"]')[1] as HTMLElement).click() })
    expect(onLink).toHaveBeenCalled()
    expect(onNew).not.toHaveBeenCalled()
    expect(document.querySelector('[role="menu"]')).toBeNull()
  })

  it('is a plain button when only one way is offered', async () => {
    const onNew = vi.fn()
    await act(async () => root.render(<AddDatasetMenu onNew={onNew} />))
    await act(async () => button('Add dataset')!.click())
    expect(onNew).toHaveBeenCalled()
    expect(document.querySelector('[role="menu"]')).toBeNull()
  })

  it('closes from its own trigger, returns focus there when the action opens nothing, and works in a modal', async () => {
    const onLink = vi.fn()
    // Inside a modal dialog: the menu opens in place, so the dialog's focus trap keeps it.
    await act(async () => root.render(<div role="dialog" aria-modal="true"><AddDatasetMenu onNew={vi.fn()} onLink={onLink} /></div>))
    const trigger = button('Add dataset')!
    await act(async () => trigger.click())
    const menu = document.querySelector('[role="menu"]')!
    expect(menu.getAttribute('tabindex')).toBe('-1')
    expect(container.contains(menu)).toBe(true)
    expect(document.activeElement?.textContent).toBe('New dataset in this script')
    await act(async () => trigger.click())
    expect(document.querySelector('[role="menu"]')).toBeNull()
    await act(async () => trigger.click())
    await act(async () => { (document.querySelectorAll('[role="menuitem"]')[1] as HTMLElement).click() })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(onLink).toHaveBeenCalled()
    expect(document.activeElement).toBe(trigger)
    // Escape closes only the menu, and gives focus back to its trigger.
    await act(async () => trigger.click())
    await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(document.querySelector('[role="menu"]')).toBeNull()
    expect(document.activeElement).toBe(trigger)
  })

  it('lets Escape close only the menu inside a modal dialog that closes on Escape', async () => {
    const onClose = vi.fn()
    function Modal() {
      const dialogRef = useRef<HTMLDivElement | null>(null)
      useModalDialog({ dialogRef, onClose })
      return <div ref={dialogRef} role="dialog" aria-modal="true"><AddDatasetMenu onNew={vi.fn()} onLink={vi.fn()} /></div>
    }
    await act(async () => root.render(<Modal />))
    // The dialog takes focus when it opens.
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    await act(async () => button('Add dataset')!.click())
    await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(document.querySelector('[role="menu"]')).toBeNull()
    expect(onClose).not.toHaveBeenCalled()
    // Focusing the [role="menu"] container itself (enabled by tabIndex={-1}) still catches Escape without closing the modal.
    await act(async () => button('Add dataset')!.click())
    const menu = document.querySelector<HTMLElement>('[role="menu"]')!
    await act(async () => menu.focus())
    expect(document.activeElement).toBe(menu)
    await act(async () => { menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(document.querySelector('[role="menu"]')).toBeNull()
    expect(onClose).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(button('Add dataset'))
    await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(onClose).toHaveBeenCalled()
  })

  it('anchors via fixed positioning inside narrow zoomed viewports and updates on --dashboard-zoom changes', async () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.getAttribute('aria-haspopup') === 'menu') {
        return { left: 310, right: 365, top: 80, bottom: 112, width: 55, height: 32, x: 310, y: 80, toJSON: () => ({}) }
      }
      if (this.getAttribute('role') === 'menu') {
        return { left: 0, right: 200, top: 0, bottom: 72, width: 200, height: 72, x: 0, y: 0, toJSON: () => ({}) }
      }
      return { left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }
    })
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 375 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 667 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.8')
      await act(async () => { root.render(<AddDatasetMenu onNew={vi.fn()} onLink={vi.fn()} />) })
      await act(async () => { button('Add dataset')!.click() })
      const menu = document.querySelector<HTMLElement>('[role="menu"]')!
      expect(menu).not.toBeNull()
      expect(menu.style.position).toBe('')
      expect(menu.style.left).toBe('')
      expect(menu.style.right).not.toBe('')
      const zoomedRight = parseFloat(menu.style.right)
      expect(Math.round(zoomedRight * 1.8)).toBe(10)

      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '1.25')
        await new Promise(resolve => setTimeout(resolve, 20))
      })
      const updatedRight = parseFloat(menu.style.right)
      expect(Math.round(updatedRight * 1.25)).toBe(10)
    } finally {
      await act(async () => root.unmount())
      rectSpy.mockRestore()
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })
})
