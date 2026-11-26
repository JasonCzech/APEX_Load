// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ActionParameterMenu } from './ScriptEditorActionEditor'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ActionParameterMenu', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => root.unmount())
    host.remove()
    document.documentElement.style.removeProperty('--dashboard-zoom')
  })

  it('compensates fixed coordinates for --dashboard-zoom and flips inside viewport bounds on edge clicks and live zoom changes', async () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('action-parameter-menu')) {
        return { left: 0, top: 0, right: 255, bottom: 90, width: 255, height: 90, x: 0, y: 0, toJSON: () => ({}) }
      }
      return { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }
    })
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.5')

      act(() => {
        root.render(
          <ActionParameterMenu
            selectionState={{
              start: 0,
              end: 5,
              selectedText: 'hello',
              x: 1220,
              y: 750,
              existingName: null,
            }}
            onOpenParameterEditor={vi.fn()}
          />,
        )
      })

      const menu = host.querySelector<HTMLElement>('.action-parameter-menu')!
      expect(menu).not.toBeNull()
      expect(parseFloat(menu.style.left)).toBeCloseTo((1220 - 255) / 1.5, 4)
      expect(parseFloat(menu.style.top)).toBeCloseTo((750 - 90) / 1.5, 4)
      const physLeft = parseFloat(menu.style.left) * 1.5
      const physTop = parseFloat(menu.style.top) * 1.5
      expect(physLeft).toBeGreaterThanOrEqual(8)
      expect(physLeft + 255).toBeLessThanOrEqual(1280 - 8)
      expect(physTop).toBeGreaterThanOrEqual(8)
      expect(physTop + 90).toBeLessThanOrEqual(800 - 8)

      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '1.8')
        await new Promise(resolve => setTimeout(resolve, 0))
      })

      expect(parseFloat(menu.style.left)).toBeCloseTo((1220 - 255) / 1.8, 4)
      expect(parseFloat(menu.style.top)).toBeCloseTo((750 - 90) / 1.8, 4)

      act(() => root.unmount())
    } finally {
      rectSpy.mockRestore()
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('subtracts scrolled fixed containing block offsets scaled by --dashboard-zoom', () => {
    const ancestor = document.createElement('div')
    ancestor.style.transform = 'translateY(0)'
    ancestor.getBoundingClientRect = () => ({ left: 60, top: 30, right: 1140, bottom: 870, width: 1080, height: 840, x: 60, y: 30, toJSON: () => ({}) })
    Object.defineProperty(ancestor, 'clientLeft', { value: 2 })
    Object.defineProperty(ancestor, 'clientTop', { value: 4 })
    Object.defineProperty(ancestor, 'scrollLeft', { value: 40 })
    Object.defineProperty(ancestor, 'scrollTop', { value: 80 })
    host.append(ancestor)
    const inner = createRoot(ancestor)
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('action-parameter-menu')) {
        return { left: 0, top: 0, right: 180, bottom: 80, width: 180, height: 80, x: 0, y: 0, toJSON: () => ({}) }
      }
      return ancestor.isSameNode(this)
        ? { left: 60, top: 30, right: 1140, bottom: 870, width: 1080, height: 840, x: 60, y: 30, toJSON: () => ({}) }
        : { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }
    })
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.5')

      act(() => {
        inner.render(
          <ActionParameterMenu
            selectionState={{
              start: 0,
              end: 5,
              selectedText: 'hello',
              x: 300,
              y: 250,
              existingName: null,
            }}
            onOpenParameterEditor={vi.fn()}
          />,
        )
      })

      const menu = ancestor.querySelector<HTMLElement>('.action-parameter-menu')!
      // origin = { left: 60 + (2 - 40) * 1.5 = 3, top: 30 + (4 - 80) * 1.5 = -84 }
      expect(parseFloat(menu.style.left)).toBeCloseTo((300 - 3) / 1.5, 4)
      expect(parseFloat(menu.style.top)).toBeCloseTo((250 - (-84)) / 1.5, 4)
      act(() => inner.unmount())
    } finally {
      rectSpy.mockRestore()
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })
})
