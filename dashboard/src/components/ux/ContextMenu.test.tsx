// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ContextMenu, { type ContextMenuItem } from './ContextMenu'
import { placeAtPoint } from './floatingPlacement'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const ITEMS: ContextMenuItem[] = [
  { id: 'wrap', label: 'Wrap in transaction…' },
  { id: 'rename', label: 'Rename…', disabled: true, reason: 'Select a transaction.' },
  { id: 'duplicate', label: 'Duplicate', separatorBefore: true },
  { id: 'delete', label: 'Delete', danger: true, separatorBefore: true },
]

const menuItems = () => Array.from(document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
const press = (key: string, init: KeyboardEventInit = {}) => act(() => {
  (document.activeElement || document.body).dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init }))
})

describe('ContextMenu', () => {
  let host: HTMLDivElement
  let root: Root | null = null
  let onSelect: ReturnType<typeof vi.fn<(id: string) => void>>
  let onClose: ReturnType<typeof vi.fn<(returnFocus: boolean) => void>>
  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
    onSelect = vi.fn<(id: string) => void>()
    onClose = vi.fn<(returnFocus: boolean) => void>()
    act(() => root!.render(<ContextMenu label="Step actions" point={{ x: 40, y: 50 }} items={ITEMS} onSelect={onSelect} onClose={onClose} />))
  })
  afterEach(() => {
    if (root) {
      act(() => root!.unmount())
      root = null
    }
    host.remove()
  })

  it('is a labelled menu on document.body with the first command focused', () => {
    const menu = document.querySelector('[role="menu"]')
    expect(menu?.getAttribute('aria-label')).toBe('Step actions')
    expect(host.contains(menu)).toBe(false)
    expect(document.activeElement?.textContent).toBe('Wrap in transaction…')
    expect(menuItems().map(item => item.parentElement?.className || '')).toEqual(['', '', 'ux-context-menu-group', 'ux-context-menu-group'])
    expect(menuItems()[3].className).toContain('danger')
  })

  it('moves focus with the arrows, Home, End and a first letter, wrapping around', () => {
    press('ArrowUp')
    expect(document.activeElement?.textContent).toBe('Delete')
    press('ArrowDown')
    expect(document.activeElement?.textContent).toBe('Wrap in transaction…')
    press('End')
    expect(document.activeElement?.textContent).toBe('Delete')
    press('Home')
    press('d')
    expect(document.activeElement?.textContent).toBe('Duplicate')
    press('d')
    expect(document.activeElement?.textContent).toBe('Delete')
  })

  it('keeps a disabled command focusable, says why, and does nothing on it', () => {
    const rename = menuItems()[1]
    expect(rename.getAttribute('aria-disabled')).toBe('true')
    expect(document.getElementById(rename.getAttribute('aria-describedby')!)?.textContent).toBe('Select a transaction.')
    act(() => rename.focus())
    expect(document.querySelector('.ux-context-menu-tip')?.textContent).toBe('Select a transaction.')
    act(() => rename.click())
    expect(onSelect).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('runs a command, closing without taking focus back (the command decides)', () => {
    act(() => menuItems()[2].click())
    expect(onClose).toHaveBeenCalledWith(false)
    expect(onSelect).toHaveBeenCalledWith('duplicate')
  })

  it('closes on Escape (returning focus) and stops it there', () => {
    const outer = vi.fn()
    document.addEventListener('keydown', outer)
    press('Escape')
    document.removeEventListener('keydown', outer)
    expect(onClose).toHaveBeenCalledWith(true)
    expect(outer).not.toHaveBeenCalled()
  })

  it('keeps its keys, an editor shortcut included, from reaching the page', () => {
    const outer = vi.fn()
    document.addEventListener('keydown', outer)
    press('z', { metaKey: true })
    press('ArrowDown')
    document.removeEventListener('keydown', outer)
    expect(outer).not.toHaveBeenCalled()
    expect(document.activeElement?.textContent).toBe('Rename…')
  })

  it('closes on an outside press and on a scroll outside it', () => {
    act(() => { document.body.dispatchEvent(new Event('pointerdown', { bubbles: true })) })
    expect(onClose).toHaveBeenLastCalledWith(false)
    onClose.mockClear()
    act(() => { document.querySelector('[role="menu"]')!.dispatchEvent(new Event('pointerdown', { bubbles: true })) })
    expect(onClose).not.toHaveBeenCalled()
    act(() => { window.dispatchEvent(new Event('scroll')) })
    expect(onClose).toHaveBeenCalledWith(false)
  })

  it('scales and clamps the disabled reason tooltip under --dashboard-zoom on a narrow viewport', async () => {
    if (root) {
      act(() => root!.unmount())
      root = null
    }
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const zoomedHost = document.createElement('div')
    document.body.append(zoomedHost)
    const zoomedRoot = createRoot(zoomedHost)
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('ux-context-menu-tip')) {
        return { left: 0, top: 0, right: 260, bottom: 120, width: 260, height: 120, x: 0, y: 0, toJSON: () => ({}) }
      }
      if (this.getAttribute('role') === 'menuitem' && this.getAttribute('aria-disabled') === 'true') {
        return { left: 180, right: 340, top: 640, bottom: 670, width: 160, height: 30, x: 180, y: 640, toJSON: () => ({}) }
      }
      return { left: 0, top: 0, right: 200, bottom: 120, width: 200, height: 120, x: 0, y: 0, toJSON: () => ({}) }
    })
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 375 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 667 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.5')
      act(() => zoomedRoot.render(<ContextMenu label="Step actions" point={{ x: 40, y: 50 }} items={ITEMS} onSelect={onSelect} onClose={onClose} />))
      const menus = document.querySelectorAll('[role="menu"]')
      const lastMenu = menus[menus.length - 1]!
      const disabledBtn = lastMenu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')[1]!
      act(() => disabledBtn.focus())
      const tip = document.querySelector<HTMLElement>('.ux-tooltip.ux-context-menu-tip')!
      expect(tip).not.toBeNull()
      expect(tip.style.zoom).toBe('1.5')
      const physicalLeft = parseFloat(tip.style.left) * 1.5
      const physicalTop = parseFloat(tip.style.top) * 1.5
      expect(physicalLeft).toBeGreaterThanOrEqual(8)
      expect(physicalLeft + 260).toBeLessThanOrEqual(375 - 8)
      expect(physicalTop).toBeGreaterThanOrEqual(8)
      expect(physicalTop + 120).toBeLessThanOrEqual(667 - 8)

      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '1.8')
        await new Promise(resolve => setTimeout(resolve, 0))
      })
      expect(tip.style.zoom).toBe('1.8')
      const zoomedLeft = parseFloat(tip.style.left) * 1.8
      const zoomedTop = parseFloat(tip.style.top) * 1.8
      expect(zoomedLeft).toBeGreaterThanOrEqual(8)
      expect(zoomedLeft + 260).toBeLessThanOrEqual(375 - 8)
      expect(zoomedTop).toBeGreaterThanOrEqual(8)
      expect(zoomedTop + 120).toBeLessThanOrEqual(667 - 8)
    } finally {
      act(() => zoomedRoot.unmount())
      zoomedHost.remove()
      rectSpy.mockRestore()
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('re-anchors the disabled reason tooltip from live item bounds when --dashboard-zoom flips the menu', async () => {
    if (root) {
      act(() => root!.unmount())
      root = null
    }
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const liveHost = document.createElement('div')
    document.body.append(liveHost)
    const liveRoot = createRoot(liveHost)
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('ux-context-menu-tip')) {
        return { left: 0, top: 0, right: 200, bottom: 40, width: 200, height: 40, x: 0, y: 0, toJSON: () => ({}) }
      }
      if (this.classList.contains('ux-context-menu')) {
        const z = parseFloat(this.style.zoom || '1') || 1
        const w = z > 1.2 ? 414 : 200
        const left = (parseFloat(this.style.left || '0') || 0) * z
        const top = (parseFloat(this.style.top || '0') || 0) * z
        return { left, top, right: left + w, bottom: top + 160, width: w, height: 160, x: left, y: top, toJSON: () => ({}) }
      }
      if (this.getAttribute('role') === 'menuitem') {
        const menu = this.closest<HTMLElement>('[role="menu"]')
        const z = parseFloat(menu?.style.zoom || '1') || 1
        const menuLeft = (parseFloat(menu?.style.left || '0') || 0) * z
        const menuWidth = z > 1.2 ? 414 : 200
        return {
          left: menuLeft + 8,
          right: menuLeft + menuWidth - 8,
          top: 150,
          bottom: 180,
          width: menuWidth - 16,
          height: 30,
          x: menuLeft + 8,
          y: 150,
          toJSON: () => ({}),
        }
      }
      return { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }
    })
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 900 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1')
      act(() => liveRoot.render(<ContextMenu label="Step actions" point={{ x: 600, y: 120 }} items={ITEMS} onSelect={onSelect} onClose={onClose} />))
      const menus = document.querySelectorAll<HTMLElement>('[role="menu"]')
      const menu = menus[menus.length - 1]!
      const disabledBtn = menu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')[1]!
      act(() => disabledBtn.focus())
      const tip = document.querySelector<HTMLElement>('.ux-tooltip.ux-context-menu-tip')!
      // At zoom 1: menu at [600..800], right edge overflows 892 so tip flips left to [394..594].
      expect(parseFloat(tip.style.left)).toBeCloseTo(394, 4)

      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '1.8')
        await new Promise(resolve => setTimeout(resolve, 0))
      })

      // At zoom 1.8: menu width 414 flips left to [186..600]; tip re-anchors right of menu at 600+6=606.
      const tipLeft = parseFloat(tip.style.left) * 1.8
      const menuRect = menu.getBoundingClientRect()
      expect(tipLeft).toBeCloseTo(menuRect.right + 6, 4)
      expect(tipLeft).toBeGreaterThan(menuRect.right)
      expect(tipLeft + 200).toBeLessThanOrEqual(900 - 8)
    } finally {
      act(() => liveRoot.unmount())
      liveHost.remove()
      rectSpy.mockRestore()
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('moves the tooltip below the flipped menu when a zoomed tip exceeds remaining horizontal space', async () => {
    if (root) {
      act(() => root!.unmount())
      root = null
    }
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const stackHost = document.createElement('div')
    document.body.append(stackHost)
    const stackRoot = createRoot(stackHost)
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('ux-context-menu-tip')) {
        return { left: 0, top: 0, right: 468, bottom: 80, width: 468, height: 80, x: 0, y: 0, toJSON: () => ({}) }
      }
      if (this.classList.contains('ux-context-menu')) {
        const z = parseFloat(this.style.zoom || '1') || 1
        const w = z > 1.2 ? 432 : 200
        const left = (parseFloat(this.style.left || '0') || 0) * z
        const top = (parseFloat(this.style.top || '0') || 0) * z
        return { left, top, right: left + w, bottom: top + 160, width: w, height: 160, x: left, y: top, toJSON: () => ({}) }
      }
      if (this.getAttribute('role') === 'menuitem') {
        const menu = this.closest<HTMLElement>('[role="menu"]')
        const z = parseFloat(menu?.style.zoom || '1') || 1
        const menuLeft = (parseFloat(menu?.style.left || '0') || 0) * z
        const menuTop = (parseFloat(menu?.style.top || '0') || 0) * z
        const menuWidth = z > 1.2 ? 432 : 200
        return {
          left: menuLeft + 8,
          right: menuLeft + menuWidth - 8,
          top: menuTop + 30,
          bottom: menuTop + 60,
          width: menuWidth - 16,
          height: 30,
          x: menuLeft + 8,
          y: menuTop + 30,
          toJSON: () => ({}),
        }
      }
      return { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }
    })
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 900 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1')
      act(() => stackRoot.render(<ContextMenu label="Step actions" point={{ x: 600, y: 120 }} items={ITEMS} onSelect={onSelect} onClose={onClose} />))
      const menus = document.querySelectorAll<HTMLElement>('[role="menu"]')
      const menu = menus[menus.length - 1]!
      const disabledBtn = menu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')[1]!
      act(() => disabledBtn.focus())

      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '1.8')
        await new Promise(resolve => setTimeout(resolve, 0))
      })

      const tip = document.querySelector<HTMLElement>('.ux-tooltip.ux-context-menu-tip')!
      const tipLeft = parseFloat(tip.style.left) * 1.8
      const tipTop = parseFloat(tip.style.top) * 1.8
      const menuBottom = (parseFloat(menu.style.top) * 1.8) + 160
      expect(tipTop).toBeCloseTo(menuBottom + 6, 4)
      expect(tipTop + 80).toBeLessThanOrEqual(600 - 8)
      expect(tipLeft).toBeGreaterThanOrEqual(8)
      expect(tipLeft + 468).toBeLessThanOrEqual(900 - 8)
    } finally {
      act(() => stackRoot.unmount())
      stackHost.remove()
      rectSpy.mockRestore()
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })
})

describe('placeAtPoint', () => {
  it('opens down-right of the point and flips to stay inside the viewport', () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 800 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 })
    expect(placeAtPoint({ x: 100, y: 100 }, { width: 200, height: 150 })).toEqual({ left: 100, top: 100 })
    expect(placeAtPoint({ x: 700, y: 550 }, { width: 200, height: 150 })).toEqual({ left: 500, top: 400 })
    expect(placeAtPoint({ x: 10, y: 590 }, { width: 200, height: 700 })).toEqual({ left: 10, top: 8 })
  })
})
