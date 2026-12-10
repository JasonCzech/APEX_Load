// @vitest-environment jsdom
import { act, useRef } from 'react'
import { createPortal } from 'react-dom'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useModalDialog } from '../../hooks/useModalDialog'
import InfoPopover from './InfoPopover'
import RowActions from './RowActions'
import { useAnchoredPopover } from './useAnchoredPopover'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function Probe({
  align = 'start',
  left,
  right = left + 20,
  top = 100,
  bottom = top + 20,
  panelWidth,
}: {
  align?: 'start' | 'end'
  left: number
  right?: number
  top?: number
  bottom?: number
  panelWidth?: number
}) {
  const { open, position, toggle, triggerRef, panelRef } = useAnchoredPopover({ align })
  return <>
    <button ref={element => {
      triggerRef.current = element
      if (element) element.getBoundingClientRect = () => ({ left, right, top, bottom, width: right - left, height: bottom - top, x: left, y: top, toJSON: () => ({}) })
    }} onClick={toggle}>open</button>
    {open && panelWidth != null && <div ref={element => {
      panelRef.current = element
      if (element) element.getBoundingClientRect = () => ({ left: 0, right: panelWidth, top: 0, bottom: 120, width: panelWidth, height: 120, x: 0, y: 0, toJSON: () => ({}) })
    }} />}
    <output>{JSON.stringify(position)}</output>
  </>
}

describe('useAnchoredPopover', () => {
  let host: HTMLDivElement
  let root: Root
  beforeEach(() => { host = document.createElement('div'); document.body.append(host); root = createRoot(host) })
  afterEach(() => { act(() => root.unmount()); host.remove() })

  it('keeps a start-aligned panel on screen for triggers in the right half', () => {
    act(() => root.render(<Probe left={100} />))
    act(() => host.querySelector('button')!.click())
    expect(JSON.parse(host.querySelector('output')!.textContent!)).toMatchObject({ left: 100 })
    act(() => host.querySelector('button')!.click())
    act(() => root.render(<Probe left={window.innerWidth - 60} />))
    act(() => host.querySelector('button')!.click())
    expect(JSON.parse(host.querySelector('output')!.textContent!)).toMatchObject({ right: 40 })
  })

  it('places the panel against a transformed ancestor, which is its containing block', () => {
    const dialog = document.createElement('div')
    dialog.style.transform = 'translateY(0)'
    dialog.getBoundingClientRect = () => ({ left: 50, top: 40, right: 850, bottom: 640, width: 800, height: 600, x: 50, y: 40, toJSON: () => ({}) })
    Object.defineProperty(dialog, 'clientWidth', { value: 800 })
    Object.defineProperty(dialog, 'clientHeight', { value: 600 })
    host.append(dialog)
    const inner = createRoot(dialog)
    try {
      act(() => inner.render(<Probe left={100} />))
      act(() => dialog.querySelector('button')!.click())
      // Trigger at viewport (100, 120): 50px right of and 84px below the dialog's corner.
      expect(JSON.parse(dialog.querySelector('output')!.textContent!)).toEqual({ left: 50, top: 84, maxHeight: 636 })
    } finally {
      act(() => inner.unmount())
    }
  })

  it('treats a backdrop-filtered ancestor as the containing block too', () => {
    const backdrop = document.createElement('div')
    backdrop.style.setProperty('backdrop-filter', 'blur(8px)')
    backdrop.getBoundingClientRect = () => ({ left: 20, top: 10, right: 820, bottom: 610, width: 800, height: 600, x: 20, y: 10, toJSON: () => ({}) })
    Object.defineProperty(backdrop, 'clientWidth', { value: 800 })
    Object.defineProperty(backdrop, 'clientHeight', { value: 600 })
    host.append(backdrop)
    const inner = createRoot(backdrop)
    try {
      act(() => inner.render(<Probe left={100} />))
      act(() => backdrop.querySelector('button')!.click())
      expect(JSON.parse(backdrop.querySelector('output')!.textContent!)).toEqual({ left: 80, top: 114, maxHeight: 636 })
    } finally {
      act(() => inner.unmount())
    }
  })

  it('compensates viewport placement for --dashboard-zoom and re-positions on zoom change', async () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1200 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.5')

      act(() => root.render(<Probe left={150} right={210} top={90} bottom={120} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 100, top: 84, maxHeight: 510 })

      act(() => root.render(<Probe left={750} right={810} top={600} bottom={630} />))
      act(() => host.querySelector('button')!.click())
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ right: 260, bottom: 204, maxHeight: 390 })

      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '0.5')
        await new Promise(resolve => setTimeout(resolve, 40))
      })
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ right: 780, bottom: 604, maxHeight: 1180 })
    } finally {
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('scales zoomed fixed containing block metrics and offsets by --dashboard-zoom', () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const backdrop = document.createElement('div')
    backdrop.style.setProperty('backdrop-filter', 'blur(8px)')
    backdrop.getBoundingClientRect = () => ({ left: 60, top: 30, right: 1140, bottom: 870, width: 1080, height: 840, x: 60, y: 30, toJSON: () => ({}) })
    Object.defineProperty(backdrop, 'clientLeft', { value: 2 })
    Object.defineProperty(backdrop, 'clientTop', { value: 2 })
    Object.defineProperty(backdrop, 'clientWidth', { value: 716 })
    Object.defineProperty(backdrop, 'clientHeight', { value: 556 })
    host.append(backdrop)
    const inner = createRoot(backdrop)
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1200 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.5')

      act(() => inner.render(<Probe align="end" left={900} right={990} top={150} bottom={180} />))
      act(() => backdrop.querySelector('button')!.click())
      expect(JSON.parse(backdrop.querySelector('output')!.textContent!)).toEqual({ right: 98, top: 102, maxHeight: 470 })

      act(() => inner.render(<Probe align="start" left={150} right={210} top={150} bottom={180} />))
      act(() => backdrop.querySelector('button')!.click())
      act(() => backdrop.querySelector('button')!.click())
      expect(JSON.parse(backdrop.querySelector('output')!.textContent!)).toEqual({ left: 58, top: 102, maxHeight: 470 })
    } finally {
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
      act(() => inner.unmount())
    }
  })

  it('clamps both horizontal viewport edges using measured panelRef width under --dashboard-zoom', () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    try {
      document.documentElement.style.setProperty('--dashboard-zoom', '1.5')

      // align="end" near the left edge flips to left margin instead of overflowing off-screen left.
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 375 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 667 })
      act(() => root.render(<Probe align="end" left={45} right={255} top={100} bottom={120} panelWidth={351} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 8 / 1.5, top: 84, maxHeight: 355 })

      // align="start" with wide panel near viewport midpoint clamps against the right margin.
      act(() => host.querySelector('button')!.click())
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1000 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 1000 })
      act(() => root.render(<Probe align="start" left={490} right={520} top={100} bottom={120} panelWidth={570} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 422 / 1.5, top: 84, maxHeight: 577 })

      // align="end" with ample space keeps right alignment.
      act(() => host.querySelector('button')!.click())
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
      act(() => root.render(<Probe align="end" left={1100} right={1200} top={100} bottom={120} panelWidth={240} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ right: 160, top: 84, maxHeight: 510 })
    } finally {
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('subtracts scrolled fixed containing block scroll offsets scaled by --dashboard-zoom', () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    const backdrop = document.createElement('div')
    backdrop.style.setProperty('backdrop-filter', 'blur(8px)')
    backdrop.getBoundingClientRect = () => ({ left: 60, top: 30, right: 1140, bottom: 870, width: 1080, height: 840, x: 60, y: 30, toJSON: () => ({}) })
    Object.defineProperty(backdrop, 'clientLeft', { value: 2 })
    Object.defineProperty(backdrop, 'clientTop', { value: 2 })
    Object.defineProperty(backdrop, 'clientWidth', { value: 716 })
    Object.defineProperty(backdrop, 'clientHeight', { value: 556 })
    Object.defineProperty(backdrop, 'scrollLeft', { value: 80 })
    Object.defineProperty(backdrop, 'scrollTop', { value: 120 })
    host.append(backdrop)
    const inner = createRoot(backdrop)
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1200 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.5')

      act(() => inner.render(<Probe align="end" left={800} right={897} top={150} bottom={180} />))
      act(() => backdrop.querySelector('button')!.click())
      expect(JSON.parse(backdrop.querySelector('output')!.textContent!)).toEqual({ right: 80, top: 222, maxHeight: 470 })

      act(() => inner.render(<Probe align="start" left={150} right={210} top={150} bottom={180} />))
      act(() => backdrop.querySelector('button')!.click())
      act(() => backdrop.querySelector('button')!.click())
      expect(JSON.parse(backdrop.querySelector('output')!.textContent!)).toEqual({ left: 138, top: 222, maxHeight: 470 })
    } finally {
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
      act(() => inner.unmount())
    }
  })

  it('clamps dynamic maxHeight to available space on the chosen side and flips above when space below is scarce', () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 375 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 667 })
      act(() => root.render(<Probe align="start" left={24} right={120} top={366} bottom={390} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 24, top: 394, maxHeight: 265 })

      document.documentElement.style.setProperty('--dashboard-zoom', '1.8')
      act(() => host.querySelector('button')!.click())
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 24 / 1.8, top: 390 / 1.8 + 4, maxHeight: 145 })

      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 200 })
      act(() => host.querySelector('button')!.click())
      act(() => root.render(<Probe align="start" left={24} right={120} top={110} bottom={118} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 24, bottom: 94, maxHeight: 98 })
    } finally {
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('clamps vertical placement inside viewport margins and avoids forcing MIN_MAX_HEIGHT past viewport edges', () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    try {
      // Trigger past bottom edge at zoom 1.8: bottom clamps to MARGIN/zoom (8/1.8) instead of escaping below viewport.
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 375 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 667 })
      document.documentElement.style.setProperty('--dashboard-zoom', '1.8')
      act(() => root.render(<Probe align="start" left={24} right={120} top={680.4} bottom={708} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({
        left: 24 / 1.8,
        bottom: 8 / 1.8,
        maxHeight: Math.floor((667 - 8) / 1.8 - 8 / 1.8),
      })

      // Trigger above top edge at zoom 1.8: top clamps to MARGIN/zoom instead of escaping above viewport.
      act(() => host.querySelector('button')!.click())
      act(() => root.render(<Probe align="start" left={24} right={120} top={-30} bottom={-5} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({
        left: 24 / 1.8,
        top: 8 / 1.8,
        maxHeight: Math.floor((667 - 8) / 1.8 - 8 / 1.8),
      })

      // Close first so zoom cleanup MutationObserver fires while idle.
      act(() => host.querySelector('button')!.click())
      document.documentElement.style.removeProperty('--dashboard-zoom')

      // Tall trigger spanning near top through >60% height opens below where more space exists.
      act(() => root.render(<Probe align="start" left={24} right={120} top={40} bottom={450} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 24, top: 454, maxHeight: 205 })

      // Short viewport caps maxHeight to remaining space above without exceeding top margin.
      act(() => host.querySelector('button')!.click())
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 140 })
      act(() => root.render(<Probe align="start" left={24} right={120} top={55} bottom={95} />))
      act(() => host.querySelector('button')!.click())
      expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 24, bottom: 89, maxHeight: 43 })
      act(() => host.querySelector('button')!.click())
    } finally {
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('lets Escape close only the panel, not an enclosing dialog listening for it', () => {
    let dialogEscapes = 0
    const onDialogKey = (event: KeyboardEvent) => { if (event.key === 'Escape') dialogEscapes += 1 }
    document.addEventListener('keydown', onDialogKey)
    try {
      act(() => root.render(<Probe left={100} />))
      act(() => host.querySelector('button')!.click())
      act(() => { host.querySelector('button')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
      expect(host.querySelector('output')!.textContent).toBe('null')
      expect(document.activeElement).toBe(host.querySelector('button'))
      expect(dialogEscapes).toBe(0)
      // Closed, the panel no longer intercepts Escape.
      act(() => { host.querySelector('button')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
      expect(dialogEscapes).toBe(1)
    } finally {
      document.removeEventListener('keydown', onDialogKey)
    }
  })

  it('portals to body .ux-popover-layer or reuses enclosing .ux-dialog-layer and computes fixedOrigin outside transformed ancestors', () => {
    function PortalProbe({ insideDialog = false }: { insideDialog?: boolean }) {
      const { open, position, toggle, containerRef, triggerRef, panelRef, portalTarget } = useAnchoredPopover({ align: 'start', portal: true })
      const content = <div ref={el => { containerRef.current = el }} style={{ transform: 'translateZ(0)' }}>
        <button ref={element => {
          triggerRef.current = element
          if (element) element.getBoundingClientRect = () => ({ left: 200, right: 240, top: 150, bottom: 180, width: 40, height: 30, x: 200, y: 150, toJSON: () => ({}) })
        }} onClick={toggle}>open</button>
        {open && portalTarget && createPortal(<div ref={panelRef} data-testid="portaled-panel" />, portalTarget)}
        <output>{JSON.stringify(position)}</output>
      </div>
      return insideDialog ? <div className="ux-dialog-layer">{content}</div> : content
    }

    act(() => root.render(<PortalProbe />))
    expect(document.querySelector('.ux-popover-layer')).toBeNull()
    act(() => host.querySelector('button')!.click())
    const layer = document.body.querySelector('.ux-popover-layer')
    expect(layer).not.toBeNull()
    const panel = layer?.querySelector('[data-testid="portaled-panel"]')
    expect(panel).not.toBeNull()
    expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({ left: 200, top: 184, maxHeight: window.innerHeight - 8 - 184 })

    // Pointerdown inside the portaled panel does not close it; outside closes and removes layer.
    act(() => { panel!.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true })) })
    expect(document.querySelector('.ux-popover-layer')).not.toBeNull()
    act(() => { document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true })) })
    expect(document.querySelector('.ux-popover-layer')).toBeNull()

    // Inside an enclosing .ux-dialog-layer without an aria-modal dialog, reuses .ux-dialog-layer and keeps it on close.
    act(() => root.render(<PortalProbe insideDialog />))
    act(() => host.querySelector('button')!.click())
    const dialogLayer = host.querySelector('.ux-dialog-layer')!
    expect(document.querySelector('.ux-popover-layer')).toBeNull()
    expect(dialogLayer.querySelector('[data-testid="portaled-panel"]')).not.toBeNull()
    act(() => host.querySelector('button')!.click())
    expect(dialogLayer.querySelector('[data-testid="portaled-panel"]')).toBeNull()
    expect(host.contains(dialogLayer)).toBe(true)
  })

  it('portals into [aria-modal="true"] inside .ux-dialog-layer so useModalDialog retains focus and Tab navigation', async () => {
    const onModalClose = vi.fn()
    function ModalWithPopovers() {
      const dialogRef = useRef<HTMLDivElement | null>(null)
      useModalDialog({ dialogRef, onClose: onModalClose })
      return <div className="ux-dialog-layer">
        <div className="modal-overlay">
          <div ref={dialogRef} className="modal" role="dialog" aria-modal="true" aria-label="Settings modal">
            <button type="button" data-testid="modal-first">Close</button>
            <div className="modal-scroll-box">
              <InfoPopover label="About item" title="Item details" trigger={<span>Info</span>}>
                <a href="#docs">Docs link</a>
                <a href="#extra">Extra link</a>
              </InfoPopover>
              <RowActions label="Checkout">
                <button type="button">Edit item</button>
              </RowActions>
            </div>
          </div>
        </div>
      </div>
    }

    await act(async () => { root.render(<ModalWithPopovers />) })
    await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 10)) })

    const modalDialog = host.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    const dialogLayer = host.querySelector<HTMLElement>('.ux-dialog-layer')!
    const infoBtn = modalDialog.querySelector<HTMLButtonElement>('button[aria-label="About item"]')!
    await act(async () => { infoBtn.click() })

    const infoPanel = document.body.querySelector<HTMLElement>('.ux-info-popover-panel')!
    expect(infoPanel).not.toBeNull()
    expect(document.querySelector('.ux-popover-layer')).toBeNull()
    expect(modalDialog.contains(infoPanel)).toBe(true)
    expect(infoPanel.parentElement).toBe(modalDialog)
    expect(dialogLayer.children.length).toBe(1)
    expect(document.activeElement).toBe(infoPanel)

    const [link, extraLink] = Array.from(infoPanel.querySelectorAll('a'))
    await act(async () => { link.focus() })
    expect(document.activeElement).toBe(link)
    const tabEvent = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    await act(async () => { link.dispatchEvent(tabEvent) })
    expect(tabEvent.defaultPrevented).toBe(false)
    await act(async () => { extraLink.focus() })
    expect(document.activeElement).toBe(extraLink)

    await act(async () => { infoPanel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(onModalClose).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(infoBtn)

    const moreBtn = modalDialog.querySelector<HTMLButtonElement>('.ux-row-actions-toggle')!
    await act(async () => { moreBtn.click() })
    const rowMenu = document.body.querySelector<HTMLElement>('.ux-row-actions-menu')!
    expect(rowMenu.parentElement).toBe(modalDialog)
    const rowAction = rowMenu.querySelector('button')!
    await act(async () => { rowAction.focus() })
    expect(document.activeElement).toBe(rowAction)

    await act(async () => { rowAction.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    expect(onModalClose).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(moreBtn)
  })

  it('traps Tab/Shift+Tab for non-focusable portaled panels and non-focusable leading regions inside useModalDialog', async () => {
    function TextOnlyPopoverModal() {
      const dialogRef = useRef<HTMLDivElement | null>(null)
      useModalDialog({ dialogRef, onClose: vi.fn() })
      return <div className="ux-dialog-layer">
        <div className="modal-overlay">
          <div ref={dialogRef} className="modal" role="dialog" aria-modal="true" aria-label="Text only popover modal">
            <div data-testid="leading-region" tabIndex={-1}>Intro</div>
            <button type="button" data-testid="modal-first">First</button>
            <InfoPopover label="About metric" title="Metric" trigger={<span>i</span>}>
              <p>Text-only details without interactive links.</p>
            </InfoPopover>
          </div>
        </div>
      </div>
    }

    await act(async () => { root.render(<TextOnlyPopoverModal />) })
    await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 10)) })

    const modalDialog = host.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    const firstBtn = modalDialog.querySelector<HTMLButtonElement>('[data-testid="modal-first"]')!
    const infoBtn = modalDialog.querySelector<HTMLButtonElement>('button[aria-label="About metric"]')!
    const leading = modalDialog.querySelector<HTMLElement>('[data-testid="leading-region"]')!

    await act(async () => { infoBtn.click() })
    const infoPanel = document.body.querySelector<HTMLElement>('.ux-info-popover-panel')!
    expect(infoPanel.parentElement).toBe(modalDialog)
    expect(document.activeElement).toBe(infoPanel)

    const forwardTab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    await act(async () => { infoPanel.dispatchEvent(forwardTab) })
    expect(forwardTab.defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(firstBtn)

    await act(async () => { leading.focus() })
    expect(document.activeElement).toBe(leading)
    const backwardTab = new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true })
    await act(async () => { leading.dispatchEvent(backwardTab) })
    expect(backwardTab.defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(infoBtn)
  })

  it('re-synchronizes anchored position on animationend when a modal transform clears', async () => {
    function AnimatedModalProbe() {
      const { open, position, toggle, containerRef, triggerRef, panelRef, portalTarget } = useAnchoredPopover({ align: 'start', portal: true })
      const dialogRef = useRef<HTMLDivElement | null>(null)
      return <div className="ux-dialog-layer">
        <div
          ref={el => {
            dialogRef.current = el
            if (el) el.getBoundingClientRect = () => ({ left: 40, right: 340, top: 80, bottom: 380, width: 300, height: 300, x: 40, y: 80, toJSON: () => ({}) })
          }}
          role="dialog"
          aria-modal="true"
          style={{ transform: 'scale(0.96)' }}
        >
          <div ref={el => { containerRef.current = el }}>
            <button
              ref={el => {
                triggerRef.current = el
                if (el) el.getBoundingClientRect = () => ({ left: 100, right: 120, top: 100, bottom: 120, width: 20, height: 20, x: 100, y: 100, toJSON: () => ({}) })
              }}
              onClick={toggle}
            >open</button>
            {open && portalTarget && createPortal(<div ref={panelRef} data-testid="animated-panel" />, portalTarget)}
          </div>
          <output>{JSON.stringify(position)}</output>
        </div>
      </div>
    }

    await act(async () => { root.render(<AnimatedModalProbe />) })
    await act(async () => { host.querySelector('button')!.click() })
    const initial = JSON.parse(host.querySelector('output')!.textContent!)
    expect(initial).toEqual({ left: 60, top: 44, maxHeight: window.innerHeight - 8 - 124 })

    const modal = host.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    await act(async () => {
      modal.style.transform = ''
      modal.dispatchEvent(new Event('animationend', { bubbles: true }))
      await new Promise(resolve => window.requestAnimationFrame(() => resolve(undefined)))
    })
    expect(JSON.parse(host.querySelector('output')!.textContent!)).toEqual({
      left: 100,
      top: 124,
      maxHeight: window.innerHeight - 8 - 124,
    })
  })
})
