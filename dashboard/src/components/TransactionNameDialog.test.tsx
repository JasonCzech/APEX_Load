// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import TransactionNameDialog from './TransactionNameDialog'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('TransactionNameDialog', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
  })

  afterEach(() => {
    document.documentElement.style.removeProperty('--dashboard-zoom')
    act(() => root.unmount())
    host.remove()
    vi.restoreAllMocks()
  })

  it('tracks initial and live --dashboard-zoom changes and recomputes scaled viewport placement', async () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('txn-name-dialog')) {
        return { left: 0, top: 0, right: 200, bottom: 120, width: 200, height: 120, x: 0, y: 0, toJSON: () => ({}) }
      }
      return { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }
    })

    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 800 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.25')

      act(() => {
        root.render(
          <TransactionNameDialog
            title="Wrap in transaction"
            point={{ x: 150, y: 100 }}
            initialName="Checkout"
            submitLabel="Wrap"
            nameInUse={() => false}
            onSubmit={vi.fn()}
            onCancel={vi.fn()}
          />,
        )
      })

      const dialog = document.body.querySelector<HTMLFormElement>('.txn-name-dialog')!
      expect(dialog).not.toBeNull()
      expect(dialog.style.zoom).toBe('1.25')
      expect(parseFloat(dialog.style.left)).toBeCloseTo(150 / 1.25, 4)
      expect(parseFloat(dialog.style.top)).toBeCloseTo(100 / 1.25, 4)

      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '1.5')
        await new Promise(resolve => setTimeout(resolve, 0))
      })

      expect(dialog.style.zoom).toBe('1.5')
      expect(parseFloat(dialog.style.left)).toBeCloseTo(150 / 1.5, 4)
      expect(parseFloat(dialog.style.top)).toBeCloseTo(100 / 1.5, 4)
    } finally {
      rectSpy.mockRestore()
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('renders SLA inputs, disables them on Grouped timing, and blocks invalid SLA values', () => {
    const onSubmit = vi.fn()
    act(() => {
      root.render(
        <TransactionNameDialog
          title="Wrap in transaction"
          point={{ x: 50, y: 50 }}
          initialName="Checkout"
          submitLabel="Wrap"
          timing={{ perStep: true, summary: t => `summary:${t}` }}
          sla={{ defaultThresholdMs: 2000, defaultRequiredMetPct: 95 }}
          nameInUse={() => false}
          onSubmit={onSubmit}
          onCancel={vi.fn()}
        />,
      )
    })

    const dialog = document.body.querySelector<HTMLFormElement>('.txn-name-dialog')!
    const threshold = dialog.querySelector<HTMLInputElement>('input[inputmode="decimal"]')!
    expect(threshold.placeholder).toBe('Inherit default (2 s)')
    expect(dialog.textContent).toContain('Exclude from default SLA')

    const groupedBtn = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Grouped')!
    act(() => groupedBtn.click())
    expect(threshold.disabled).toBe(true)
    expect(dialog.querySelector('[data-testid="txn-name-sla-disabled-reason"]')?.textContent).toContain('iteration transaction')

    const spanBtn = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Timed span')!
    act(() => spanBtn.click())
    expect(threshold.disabled).toBe(false)

    const setValue = (el: HTMLInputElement, v: string) => {
      const desc = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
      desc?.set?.call(el, v)
      el.dispatchEvent(new Event('input', { bubbles: true }))
      el.dispatchEvent(new Event('change', { bubbles: true }))
    }
    act(() => setValue(threshold, '0'))
    const submit = dialog.querySelector<HTMLButtonElement>('button[type="submit"]')!
    expect(submit.disabled).toBe(true)
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('greater than 0')

    act(() => setValue(threshold, '0.75'))
    expect(submit.disabled).toBe(false)
    act(() => { dialog.requestSubmit() })
    expect(onSubmit).toHaveBeenCalledWith('Checkout', 'span', { thresholdMs: 750, requiredMetPct: undefined })
  })
})
