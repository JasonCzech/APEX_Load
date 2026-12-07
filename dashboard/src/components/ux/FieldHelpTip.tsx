import {
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from 'react'
import { createPortal } from 'react-dom'
import { dashboardZoom } from './floatingPlacement'
import { SuppressWorkspaceFieldHelpContext } from './fieldHelpContext'
import './ux.css'

const MARGIN = 8
const GAP = 6
const HIDE_DELAY_MS = 140
const isSet = (value: string) => Boolean(value) && value !== 'none'

function fixedOrigin(element: HTMLElement, zoom: number) {
  for (let node = element.parentElement; node && node !== document.body; node = node.parentElement) {
    const style = getComputedStyle(node)
    const backdrop = style.backdropFilter || style.getPropertyValue('-webkit-backdrop-filter')
    if (
      isSet(style.transform)
      || isSet(style.filter)
      || isSet(backdrop)
      || isSet(style.perspective)
      || /paint|layout|strict|content/.test(style.contain || '')
      || /transform|filter|perspective/.test(style.willChange || '')
    ) {
      const rect = node.getBoundingClientRect()
      const left = rect.left + (node.clientLeft - node.scrollLeft) * zoom
      const top = rect.top + (node.clientTop - node.scrollTop) * zoom
      return { left, top, right: left + node.clientWidth * zoom, bottom: top + node.clientHeight * zoom }
    }
  }
  return { left: 0, top: 0, right: window.innerWidth || 1024, bottom: window.innerHeight || 768 }
}

function isTriggerHidden(trigger: HTMLButtonElement | null): boolean {
  if (!trigger || !trigger.isConnected || trigger.closest('[hidden], [inert]')) return true
  for (let node: HTMLElement | null = trigger; node && node !== document.documentElement; node = node.parentElement) {
    const style = getComputedStyle(node)
    if (style.display === 'none' || style.visibility === 'hidden') return true
  }
  return false
}

export interface FieldHelpTipProps {
  /** Accessible label for the ? trigger, e.g. "About request HTTP version". */
  label: string
  /** Optional heading displayed at the top of the help panel. */
  title?: string
  /** Preferred side relative to the ? trigger; flips automatically near viewport edges. */
  placement?: 'below' | 'above' | 'right'
  className?: string
  /** Keep visible even inside workspaces that route inline field help to the companion rail. */
  allowInSuppressedContext?: boolean
  children: ReactNode
}

/**
 * Compact "?" help toggletip for form labels and section headers.
 * Opens on pointer hover, keyboard focus (without stealing focus), and click/tap;
 * stays open while hovered over the panel (WCAG 1.4.13) and dismisses on Escape.
 * Always place outside <label> inside `.field-label-with-help` so field accessible names stay exact.
 */
export default function FieldHelpTip({
  label,
  title,
  placement = 'below',
  className = '',
  allowInSuppressedContext = false,
  children,
}: FieldHelpTipProps) {
  const suppressWorkspaceHelp = useContext(SuppressWorkspaceFieldHelpContext)
  const panelId = useId()
  const triggerRef = useRef<HTMLButtonElement | null>(null)
  const panelRef = useRef<HTMLDivElement | null>(null)
  const hideTimerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const pointerDownOnTriggerRef = useRef(false)
  const pointerDownInPanelRef = useRef(false)
  const hoveredRef = useRef(false)

  const [hovered, setHovered] = useState(false)
  const [focused, setFocused] = useState(false)
  const [pinned, setPinned] = useState(false)
  const [portalTarget, setPortalTarget] = useState<Element | null>(null)
  const [position, setPosition] = useState<CSSProperties>({ left: MARGIN, top: MARGIN })

  const updateHovered = useCallback((next: boolean) => {
    hoveredRef.current = next
    setHovered(next)
  }, [])

  const open = hovered || focused || pinned

  const clearHideTimer = useCallback(() => {
    if (hideTimerRef.current !== undefined) {
      clearTimeout(hideTimerRef.current)
      hideTimerRef.current = undefined
    }
  }, [])

  const scheduleHide = useCallback(() => {
    clearHideTimer()
    hideTimerRef.current = setTimeout(() => {
      updateHovered(false)
    }, HIDE_DELAY_MS)
  }, [clearHideTimer, updateHovered])

  const dismissAll = useCallback(() => {
    clearHideTimer()
    pointerDownOnTriggerRef.current = false
    pointerDownInPanelRef.current = false
    updateHovered(false)
    setFocused(false)
    setPinned(false)
  }, [clearHideTimer, updateHovered])

  useEffect(() => {
    const clearPendingPointer = (event: PointerEvent) => {
      const target = event.target instanceof Node ? event.target : null
      if (!target || !triggerRef.current?.contains(target)) {
        pointerDownOnTriggerRef.current = false
      }
      if (pointerDownInPanelRef.current) {
        pointerDownInPanelRef.current = false
        if (document.activeElement !== triggerRef.current) {
          setFocused(false)
        }
      }
    }
    window.addEventListener('pointerup', clearPendingPointer)
    window.addEventListener('pointercancel', clearPendingPointer)
    return () => {
      clearHideTimer()
      window.removeEventListener('pointerup', clearPendingPointer)
      window.removeEventListener('pointercancel', clearPendingPointer)
    }
  }, [clearHideTimer])

  useLayoutEffect(() => {
    if (!open) {
      setPortalTarget(null)
      return
    }
    const modalHost = triggerRef.current?.closest(
      '[role="dialog"][aria-modal="true"], [role="alertdialog"][aria-modal="true"], dialog[open][aria-modal="true"], .ux-dialog-layer',
    )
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
  }, [open])

  const updatePosition = useCallback(() => {
    const trigger = triggerRef.current
    const rect = trigger?.getBoundingClientRect()
    if (!trigger || !rect) return
    const zoom = dashboardZoom()
    const origin = fixedOrigin(panelRef.current ?? trigger, zoom)
    const minMargin = MARGIN / zoom
    const scaledGap = GAP / zoom
    const maxRight = origin.right - MARGIN
    const maxBottom = origin.bottom - MARGIN
    const bL = (rect.left - origin.left) / zoom
    const bR = (rect.right - origin.left) / zoom
    const bT = (rect.top - origin.top) / zoom
    const bB = (rect.bottom - origin.top) / zoom
    const bH = rect.height / zoom
    const availW = (maxRight - origin.left) / zoom
    const availH = (maxBottom - origin.top) / zoom
    const panelRect = panelRef.current?.getBoundingClientRect()
    const tipW = panelRect && panelRect.width > 0 ? panelRect.width / zoom : 280
    const tipH = panelRect && panelRect.height > 0 ? panelRect.height / zoom : 96

    if (placement === 'right' && bR + scaledGap + tipW <= availW) {
      setPosition({ left: bR + scaledGap, top: Math.max(minMargin, Math.min(bT + (bH - tipH) / 2, availH - tipH)) })
      return
    }

    const preferAbove =
      placement === 'above'
        ? bT - scaledGap - tipH >= minMargin || bT > availH - bB
        : bB + scaledGap + tipH > availH && bT - scaledGap - tipH >= minMargin

    const top = preferAbove
      ? Math.max(minMargin, bT - tipH - scaledGap)
      : Math.max(minMargin, Math.min(bB + scaledGap, availH - tipH))
    setPosition({ left: Math.max(minMargin, Math.min(bL - 6 / zoom, availW - tipW)), top })
  }, [placement])

  useLayoutEffect(() => {
    if (!open) return
    updatePosition()
  }, [open, portalTarget, updatePosition])

  useEffect(() => {
    if (!open) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      if (isTriggerHidden(triggerRef.current)) {
        dismissAll()
        return
      }
      event.stopPropagation()
      dismissAll()
    }
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target instanceof Node ? event.target : null
      if (target && panelRef.current?.contains(target)) {
        pointerDownInPanelRef.current = true
        if (!hoveredRef.current) setPinned(true)
        return
      }
      if (!target || !triggerRef.current?.contains(target)) {
        dismissAll()
      }
    }
    let frame = 0
    const onViewportChange = (event?: Event) => {
      if (event?.target instanceof Node && panelRef.current?.contains(event.target)) return
      if (frame) return
      frame = window.requestAnimationFrame(() => {
        frame = 0
        if (isTriggerHidden(triggerRef.current)) {
          dismissAll()
          return
        }
        const rect = triggerRef.current?.getBoundingClientRect()
        if (
          !rect
          || rect.bottom < 0
          || rect.top > window.innerHeight
          || rect.right < 0
          || rect.left > window.innerWidth
        ) {
          dismissAll()
          return
        }
        updatePosition()
      })
    }
    let visibilityObserver: MutationObserver | undefined
    let rootStyleObserver: MutationObserver | undefined
    let panelResizeObserver: ResizeObserver | undefined
    if (typeof MutationObserver !== 'undefined') {
      visibilityObserver = new MutationObserver(() => {
        if (isTriggerHidden(triggerRef.current)) {
          dismissAll()
        }
      })
      for (let node: Element | null = triggerRef.current?.parentElement ?? null; node && node !== document.documentElement; node = node.parentElement) {
        visibilityObserver.observe(node, {
          attributes: true,
          attributeFilter: ['hidden', 'inert', 'style', 'class', 'data-author-pane', 'data-debug-pane', 'data-narrow-pane'],
        })
      }
      rootStyleObserver = new MutationObserver(() => onViewportChange())
      rootStyleObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    }
    if (typeof ResizeObserver !== 'undefined' && panelRef.current) {
      panelResizeObserver = new ResizeObserver(() => updatePosition())
      panelResizeObserver.observe(panelRef.current)
    }
    window.addEventListener('keydown', onKeyDown, true)
    window.addEventListener('pointerdown', onPointerDown)
    window.addEventListener('scroll', onViewportChange, true)
    window.addEventListener('resize', onViewportChange)
    return () => {
      visibilityObserver?.disconnect()
      rootStyleObserver?.disconnect()
      panelResizeObserver?.disconnect()
      window.removeEventListener('keydown', onKeyDown, true)
      window.removeEventListener('pointerdown', onPointerDown)
      window.removeEventListener('scroll', onViewportChange, true)
      window.removeEventListener('resize', onViewportChange)
      if (frame) window.cancelAnimationFrame(frame)
    }
  }, [clearHideTimer, dismissAll, open, portalTarget, updatePosition])

  if (suppressWorkspaceHelp && !allowInSuppressedContext) {
    return null
  }

  return (
    <span className={`ux-field-help-wrap${className ? ` ${className}` : ''}`}>
      <button
        ref={triggerRef}
        type="button"
        className="ux-field-help-tip"
        aria-label={label}
        aria-expanded={open}
        aria-describedby={open ? panelId : undefined}
        onPointerDown={event => {
          if (event.button !== 0) return
          pointerDownOnTriggerRef.current = true
        }}
        onPointerCancel={() => {
          pointerDownOnTriggerRef.current = false
        }}
        onMouseEnter={() => {
          clearHideTimer()
          updateHovered(true)
        }}
        onMouseLeave={scheduleHide}
        onFocus={() => {
          if (pointerDownOnTriggerRef.current) {
            pointerDownOnTriggerRef.current = false
            return
          }
          setFocused(true)
        }}
        onBlur={() => {
          pointerDownOnTriggerRef.current = false
          if (!pointerDownInPanelRef.current) setFocused(false)
        }}
        onClick={event => {
          event.stopPropagation()
          clearHideTimer()
          pointerDownOnTriggerRef.current = false
          if (pinned) {
            dismissAll()
          } else {
            setPinned(true)
          }
        }}
      >
        <span aria-hidden="true">?</span>
      </button>
      {open &&
        portalTarget &&
        createPortal(
          <div
            ref={panelRef}
            id={panelId}
            role="tooltip"
            className="ux-field-help-panel"
            style={position}
            onMouseEnter={() => {
              clearHideTimer()
              updateHovered(true)
            }}
            onMouseLeave={() => {
              if (!pinned) scheduleHide()
            }}
          >
            {title && <strong className="ux-field-help-title">{title}</strong>}
            <div className="ux-field-help-body">{children}</div>
          </div>,
          portalTarget,
        )}
    </span>
  )
}
