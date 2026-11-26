import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'

import { dashboardZoom } from './floatingPlacement'

const MARGIN = 8
const GAP = 4
const MIN_MAX_HEIGHT = 80
const isSet = (value: string) => Boolean(value) && value !== 'none'

function samePosition(a: CSSProperties | null, b: CSSProperties | null): boolean {
  if (a === b) return true
  if (!a || !b) return false
  return a.left === b.left && a.right === b.right && a.top === b.top && a.bottom === b.bottom && a.maxHeight === b.maxHeight
}

/**
 * The box a fixed-position panel is placed in: the nearest ancestor that
 * creates a containing block for fixed descendants (a transformed dialog, or a
 * glass panel or modal backdrop with a backdrop filter), or the viewport.
 */
function fixedOrigin(element: HTMLElement, zoom: number) {
  for (let node = element.parentElement; node && node !== document.body; node = node.parentElement) {
    const style = getComputedStyle(node)
    const backdrop = style.backdropFilter || style.getPropertyValue('-webkit-backdrop-filter')
    if (isSet(style.transform) || isSet(style.filter) || isSet(backdrop) || isSet(style.perspective)
      || /paint|layout|strict|content/.test(style.contain || '') || /transform|filter|perspective/.test(style.willChange || '')) {
      const rect = node.getBoundingClientRect()
      const left = rect.left + (node.clientLeft - node.scrollLeft) * zoom
      const top = rect.top + (node.clientTop - node.scrollTop) * zoom
      return { left, top, right: left + node.clientWidth * zoom, bottom: top + node.clientHeight * zoom }
    }
  }
  return { left: 0, top: 0, right: window.innerWidth, bottom: window.innerHeight }
}

/**
 * A panel anchored to its trigger: fixed position (so a scrolling table cannot
 * clip it), opening upward for triggers in the lower part of the viewport,
 * following the trigger as the page scrolls and closing once it leaves the
 * viewport, on an outside pointer press, or on Escape (which returns focus to
 * the trigger and goes no further, so an enclosing dialog stays open).
 * `align` lines the panel up with the trigger's start or end edge (start flips
 * to end in the right half of the viewport, so the panel stays on screen).
 */
export function useAnchoredPopover<Trigger extends HTMLElement = HTMLButtonElement>({
  align = 'end',
  portal = false,
}: { align?: 'start' | 'end'; portal?: boolean } = {}) {
  const [position, setPosition] = useState<CSSProperties | null>(null)
  const [portalTarget, setPortalTarget] = useState<Element | null>(null)
  const open = position !== null
  const containerRef = useRef<HTMLElement | null>(null)
  const triggerRef = useRef<Trigger | null>(null)
  const panelRef = useRef<HTMLDivElement | null>(null)

  const close = useCallback((returnFocus: boolean) => {
    setPosition(null)
    if (returnFocus) triggerRef.current?.focus()
  }, [])

  useLayoutEffect(() => {
    if (!portal || !open) {
      setPortalTarget(null)
      return
    }
    const modalHost = triggerRef.current?.closest('[role="dialog"][aria-modal="true"], [role="alertdialog"][aria-modal="true"], .ux-dialog-layer')
    if (modalHost) {
      setPortalTarget(modalHost)
      return
    }
    const layer = document.createElement('div')
    layer.className = 'ux-popover-layer'
    document.body.appendChild(layer)
    setPortalTarget(layer)
    return () => {
      layer.remove()
    }
  }, [open, portal])

  const placement = useCallback((): CSSProperties | null => {
    const trigger = triggerRef.current
    const rect = trigger?.getBoundingClientRect()
    if (!trigger || !rect) return null
    const zoom = dashboardZoom()
    const minSpace = MIN_MAX_HEIGHT / zoom
    const availableBelow = (window.innerHeight - rect.bottom - MARGIN) / zoom - GAP
    const availableAbove = (rect.top - MARGIN) / zoom - GAP
    const above = (rect.bottom > window.innerHeight * 0.6 && (availableAbove >= minSpace || availableAbove >= availableBelow))
      || (availableBelow < minSpace && availableAbove > availableBelow)
    // A start-aligned panel whose trigger sits in the right half would run off
    // screen, so it lines up with the trigger's end edge instead.
    const fromEnd = align === 'end' || rect.left > window.innerWidth / 2
    // Offsets are measured from the panel's containing block, which is the
    // viewport unless an ancestor (such as an animated dialog) creates one.
    const origin = fixedOrigin(panelRef.current ?? trigger, zoom)
    const panelWidth = panelRef.current?.getBoundingClientRect().width || 0
    let horizontal: CSSProperties
    if (panelWidth > 0) {
      if (fromEnd) {
        const clampedRightEdge = Math.min(window.innerWidth - MARGIN, rect.right)
        horizontal = clampedRightEdge - panelWidth >= MARGIN
          ? { right: (Math.max(MARGIN, window.innerWidth - rect.right) - (window.innerWidth - origin.right)) / zoom }
          : { left: (MARGIN - origin.left) / zoom }
      } else {
        const maxLeft = Math.max(MARGIN, window.innerWidth - MARGIN - panelWidth)
        const clampedLeft = Math.min(maxLeft, Math.max(MARGIN, rect.left))
        horizontal = { left: (clampedLeft - origin.left) / zoom }
      }
    } else {
      horizontal = fromEnd
        ? { right: (Math.max(MARGIN, window.innerWidth - rect.right) - (window.innerWidth - origin.right)) / zoom }
        : { left: (Math.max(MARGIN, rect.left) - origin.left) / zoom }
    }
    const maxEdge = Math.max(MARGIN, window.innerHeight - MARGIN)
    const verticalOffset = above
      ? Math.max((origin.bottom - maxEdge) / zoom, Math.min((origin.bottom - MARGIN) / zoom, (origin.bottom - rect.top) / zoom + GAP))
      : Math.max((MARGIN - origin.top) / zoom, Math.min((maxEdge - origin.top) / zoom, (rect.bottom - origin.top) / zoom + GAP))
    const maxHeight = Math.floor(Math.max(0, above
      ? (origin.bottom - MARGIN) / zoom - verticalOffset
      : (window.innerHeight - MARGIN - origin.top) / zoom - verticalOffset))
    return {
      ...horizontal,
      ...(above ? { bottom: verticalOffset } : { top: verticalOffset }),
      maxHeight,
    }
  }, [align])

  useLayoutEffect(() => {
    if (!open) return
    const next = placement()
    setPosition(current => (samePosition(current, next) ? current : next))
  }, [open, placement, portalTarget])

  const toggle = useCallback(() => {
    setPosition(current => current ? null : placement())
  }, [placement])

  useEffect(() => {
    if (!open) return
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node | null
      if (!containerRef.current?.contains(target) && !panelRef.current?.contains(target)) close(false)
    }
    // Capture phase, and the event stops here: Escape closes only this panel,
    // not a dialog or row underneath that also listens for it.
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.stopPropagation()
      close(true)
    }
    let frame = 0
    const follow = () => {
      if (frame) return
      // One measurement per frame, however many scroll events arrive.
      frame = window.requestAnimationFrame(() => {
        frame = 0
        const rect = triggerRef.current?.getBoundingClientRect()
        if (!rect || rect.bottom < 0 || rect.top > window.innerHeight || rect.right < 0 || rect.left > window.innerWidth) return close(false)
        const next = placement()
        setPosition(current => (samePosition(current, next) ? current : next))
      })
    }
    const onScroll = (event: Event) => {
      if (!panelRef.current?.contains(event.target as Node)) follow()
    }
    window.addEventListener('pointerdown', onPointerDown)
    window.addEventListener('keydown', onKeyDown, true)
    window.addEventListener('scroll', onScroll, true)
    window.addEventListener('resize', follow)
    window.addEventListener('animationend', follow, true)
    window.addEventListener('animationcancel', follow, true)
    window.addEventListener('transitionend', follow, true)
    window.addEventListener('transitioncancel', follow, true)
    const rootStyleObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(follow)
    if (rootStyleObserver) {
      rootStyleObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    }
    return () => {
      window.removeEventListener('pointerdown', onPointerDown)
      window.removeEventListener('keydown', onKeyDown, true)
      window.removeEventListener('scroll', onScroll, true)
      window.removeEventListener('resize', follow)
      window.removeEventListener('animationend', follow, true)
      window.removeEventListener('animationcancel', follow, true)
      window.removeEventListener('transitionend', follow, true)
      window.removeEventListener('transitioncancel', follow, true)
      rootStyleObserver?.disconnect()
      if (frame) window.cancelAnimationFrame(frame)
    }
  }, [close, open, placement])

  return { open, position, toggle, close, containerRef, triggerRef, panelRef, portalTarget }
}
