import { useCallback, useEffect, useRef } from 'react'

const ITEM_SELECTOR = 'button, a[href], summary'
const NEXT_KEYS = new Set(['ArrowDown', 'ArrowRight'])
const PREVIOUS_KEYS = new Set(['ArrowUp', 'ArrowLeft'])
const NARROW_BREAKPOINT_PX = 1100
const BOTTOM_GAP_PX = 28 // aligns with .main-content bottom padding (28px)
const MIN_RAIL_HEIGHT_PX = 160
const DEFAULT_MAX_HEIGHT_PROPERTY = '--section-nav-max-height'

export interface SectionListKeysOptions {
  /** Custom CSS property set on wide screens to bound rail height to the visible viewport. */
  maxHeightProperty?: string
}

export interface ViewportMaxHeightOptions {
  /** Custom CSS property set on wide screens to bound rail height to the visible viewport. */
  maxHeightProperty?: string
  /** Minimum viewport width (px) before sticky height bounding activates (default 1101; 0 bounds at all widths). */
  minWidthPx?: number
  /** Extra clearance preserved below the element above the viewport/scroller bottom edge (default 28). */
  bottomGapPx?: number
  /** Minimum clamped height in px when viewport/scroller space is tight (default 160). */
  minHeightPx?: number
}

function attachSectionNavMaxHeight(
  el: HTMLElement,
  cssVarName: string,
  narrowBreakpointPx = NARROW_BREAKPOINT_PX,
  bottomGapPx = BOTTOM_GAP_PX,
  minHeightPx = MIN_RAIL_HEIGHT_PX,
): () => void {
  const scroller = el.closest<HTMLElement>('.main-content')
  let rafId: number | null = null
  const narrowMedia = narrowBreakpointPx >= 0 && typeof window.matchMedia === 'function'
    ? window.matchMedia(`(width <= ${narrowBreakpointPx}px)`)
    : null

  const updateMaxHeight = () => {
    if (!el.isConnected) return
    const isNarrow = narrowBreakpointPx >= 0 && (
      narrowMedia && typeof narrowMedia.matches === 'boolean'
        ? narrowMedia.matches
        : window.innerWidth <= narrowBreakpointPx
    )
    // Narrow screens collapse side panels into stacked or inline layouts.
    if (isNarrow || el.hidden || el.closest('[hidden]')) {
      el.style.removeProperty(cssVarName)
      return
    }
    const rect = el.getBoundingClientRect()
    // In headless/JSDOM test environments without layout or when hidden by CSS:
    if (rect.width === 0 && rect.height === 0 && rect.top === 0) return

    const scrollerRect = scroller ? scroller.getBoundingClientRect() : null
    const hasScrollerLayout = Boolean(scrollerRect && (scrollerRect.height > 0 || scrollerRect.bottom > 0))
    const parsedZoom = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--dashboard-zoom'))
    const zoomVal = Number.isFinite(parsedZoom) && parsedZoom > 0 ? parsedZoom : 1
    const containerBottom = hasScrollerLayout ? scrollerRect!.bottom : window.innerHeight
    const containerTop = hasScrollerLayout ? scrollerRect!.top : 0
    const effectiveTop = Math.max(rect.top, containerTop)
    const availableZoomed = Math.floor((containerBottom - effectiveTop) / zoomVal - bottomGapPx)
    const maxH = Math.max(minHeightPx, availableZoomed)
    const nextValue = `${maxH}px`
    if (el.style.getPropertyValue(cssVarName) !== nextValue) {
      el.style.setProperty(cssVarName, nextValue)
    }
  }

  const scheduleUpdate = () => {
    if (rafId !== null) return
    rafId = window.requestAnimationFrame(() => {
      rafId = null
      updateMaxHeight()
    })
  }

  updateMaxHeight()
  scroller?.addEventListener('scroll', scheduleUpdate, { passive: true })
  window.addEventListener('resize', scheduleUpdate, { passive: true })
  narrowMedia?.addEventListener?.('change', scheduleUpdate)

  let ro: ResizeObserver | undefined
  const observedSiblings = new Set<Element>()
  const observeScrollerSiblings = () => {
    if (!ro || !scroller) return
    const nextSiblings = new Set<Element>()
    for (const child of Array.from(scroller.children)) {
      if (child !== el && !child.contains(el)) nextSiblings.add(child)
    }
    for (const sibling of observedSiblings) {
      if (!nextSiblings.has(sibling)) {
        ro.unobserve(sibling)
        observedSiblings.delete(sibling)
      }
    }
    for (const sibling of nextSiblings) {
      if (!observedSiblings.has(sibling)) {
        ro.observe(sibling)
        observedSiblings.add(sibling)
      }
    }
  }
  if (typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(() => scheduleUpdate())
    if (scroller) ro.observe(scroller)
    const workspace = el.closest<HTMLElement>('.page, .help-workspace')
    if (workspace) ro.observe(workspace)
    observeScrollerSiblings()
  }

  let elMo: MutationObserver | undefined
  let scrollerMo: MutationObserver | undefined
  let rootMo: MutationObserver | undefined
  if (typeof MutationObserver !== 'undefined') {
    elMo = new MutationObserver(() => scheduleUpdate())
    elMo.observe(el, { attributes: true, attributeFilter: ['hidden', 'class'] })
    if (el.parentElement) elMo.observe(el.parentElement, { attributes: true, attributeFilter: ['hidden', 'class'] })
    if (scroller) {
      scrollerMo = new MutationObserver(() => {
        observeScrollerSiblings()
        scheduleUpdate()
      })
      scrollerMo.observe(scroller, { childList: true })
    }
    rootMo = new MutationObserver(() => scheduleUpdate())
    rootMo.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
  }

  return () => {
    if (rafId !== null) window.cancelAnimationFrame(rafId)
    scroller?.removeEventListener('scroll', scheduleUpdate)
    window.removeEventListener('resize', scheduleUpdate)
    narrowMedia?.removeEventListener?.('change', scheduleUpdate)
    ro?.disconnect()
    observedSiblings.clear()
    elMo?.disconnect()
    scrollerMo?.disconnect()
    rootMo?.disconnect()
    el.style.removeProperty(cssVarName)
  }
}

function isInsideClosedDetails(item: HTMLElement): boolean {
  let cursor: HTMLElement | null = item
  while (cursor) {
    const closed: HTMLDetailsElement | null = cursor.closest<HTMLDetailsElement>('details:not([open])')
    if (!closed) return false
    if (item.closest('summary')?.parentElement !== closed) return true
    cursor = closed.parentElement
  }
  return false
}

function listItems(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(ITEM_SELECTOR))
    .filter(item => !(item as HTMLButtonElement).disabled && !item.closest('[hidden]') && !isInsideClosedDetails(item))
}

function setRovingStop(root: HTMLElement, stop: HTMLElement | undefined) {
  for (const item of Array.from(root.querySelectorAll<HTMLElement>(ITEM_SELECTOR))) {
    item.tabIndex = item === stop ? 0 : -1
  }
}

function syncRovingStop(root: HTMLElement) {
  const items = listItems(root)
  const focused = items.find(item => item === document.activeElement)
  setRovingStop(root, focused || items.find(item => item.getAttribute('aria-current') === 'page') || items[0])
}

function handleToggle(this: HTMLElement) {
  syncRovingStop(this)
}

function handleKeyDown(this: HTMLElement, event: KeyboardEvent) {
  if (event.altKey || event.ctrlKey || event.metaKey) return
  const items = listItems(this)
  const index = items.indexOf(event.target as HTMLElement)
  if (index < 0) return
  let next: HTMLElement | undefined
  if (NEXT_KEYS.has(event.key)) next = items[(index + 1) % items.length]
  else if (PREVIOUS_KEYS.has(event.key)) next = items[(index - 1 + items.length) % items.length]
  else if (event.key === 'Home') next = items[0]
  else if (event.key === 'End') next = items[items.length - 1]
  if (!next) return
  event.preventDefault()
  setRovingStop(this, next)
  next.focus()
}

/**
 * Section lists (Settings, Access, Help) are one Tab stop: Tab lands on the
 * current entry, and Arrow keys, Home and End move between entries. Arrow
 * Left/Right also work, for the single-row layout used at narrow widths.
 *
 * Returns a ref for the list container; the key listener follows whichever
 * element it is attached to, however late that element mounts.
 */
export function useSectionListKeys(options?: SectionListKeysOptions) {
  const maxHeightProperty = options?.maxHeightProperty || DEFAULT_MAX_HEIGHT_PROPERTY
  const rootRef = useRef<HTMLElement | null>(null)
  const cleanupHeightRef = useRef<(() => void) | null>(null)
  const ref = useCallback((element: HTMLElement | null) => {
    rootRef.current?.removeEventListener('keydown', handleKeyDown)
    rootRef.current?.removeEventListener('toggle', handleToggle, true)
    cleanupHeightRef.current?.()
    cleanupHeightRef.current = null
    rootRef.current = element
    if (element) {
      element.addEventListener('keydown', handleKeyDown)
      element.addEventListener('toggle', handleToggle, true)
      cleanupHeightRef.current = attachSectionNavMaxHeight(element, maxHeightProperty)
    }
  }, [maxHeightProperty])

  // Re-applied after every render so entries added by search or permissions
  // join the roving set; the current entry (or the first) keeps the Tab stop.
  useEffect(() => {
    const root = rootRef.current
    if (!root) return
    syncRovingStop(root)
  })

  return ref
}

/**
 * Bounds a sticky side-rail element's CSS max-height custom property to the
 * visible viewport height without applying roving tabindex management.
 */
export function useViewportMaxHeight(options?: ViewportMaxHeightOptions) {
  const maxHeightProperty = options?.maxHeightProperty || DEFAULT_MAX_HEIGHT_PROPERTY
  const minWidthPx = options?.minWidthPx
  const narrowBreakpointPx = minWidthPx === undefined ? NARROW_BREAKPOINT_PX : minWidthPx - 1
  const bottomGapPx = options?.bottomGapPx ?? BOTTOM_GAP_PX
  const minHeightPx = options?.minHeightPx ?? MIN_RAIL_HEIGHT_PX
  const cleanupRef = useRef<(() => void) | null>(null)
  return useCallback((element: HTMLElement | null) => {
    cleanupRef.current?.()
    cleanupRef.current = null
    if (element) {
      cleanupRef.current = attachSectionNavMaxHeight(
        element,
        maxHeightProperty,
        narrowBreakpointPx,
        bottomGapPx,
        minHeightPx,
      )
    }
  }, [bottomGapPx, maxHeightProperty, minHeightPx, narrowBreakpointPx])
}
