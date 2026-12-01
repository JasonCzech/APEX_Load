// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SlideOverDrawer from './SlideOverDrawer'

vi.unmock('./DialogLayer')
vi.unmock('./confirmAction')

describe('SlideOverDrawer', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
  })

  it('docks a right slide-over drawer with custom width inside DialogLayer without legacy .modal class', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(
        <SlideOverDrawer open title="Configure chart" subtitle="Percentile selection" widthPx={560} onClose={onClose}>
          <p>Drawer body</p>
        </SlideOverDrawer>,
      )
    })

    const drawer = document.body.querySelector<HTMLElement>('.ux-dialog-layer .ux-slide-over-drawer')
    expect(drawer).not.toBeNull()
    expect(drawer?.classList.contains('modal')).toBe(false)
    expect(drawer?.style.getPropertyValue('--drawer-width')).toBe('560px')
    expect(drawer?.getAttribute('aria-modal')).toBe('true')
    expect(drawer?.querySelector('.ux-modal-title')?.textContent).toBe('Configure chart')
    expect(drawer?.querySelector('.ux-modal-subtitle')?.textContent).toBe('Percentile selection')

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('ignores discard confirmation if the drawer closes or becomes busy before confirmAction settles', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(
        <SlideOverDrawer open hasUnsavedChanges title="Guarded drawer" onClose={onClose}>
          <p>Body</p>
        </SlideOverDrawer>,
      )
    })

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await Promise.resolve()
    })
    const discardBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.ux-confirmation button'))
      .find(b => b.textContent === 'Discard')!
    expect(discardBtn).toBeTruthy()

    await act(async () => {
      root.render(
        <SlideOverDrawer open busy hasUnsavedChanges title="Guarded drawer" onClose={onClose}>
          <p>Body</p>
        </SlideOverDrawer>,
      )
    })
    await act(async () => {
      discardBtn.click()
    })
    expect(onClose).not.toHaveBeenCalled()
  })
})
