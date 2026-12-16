import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { createPortal } from 'react-dom'
import { dashboardZoom, placeAtPoint } from './ux/floatingPlacement'

export type GroupSettingsDialogKind = 'runtime-settings' | 'parameters'

export interface GroupActionsMenuRequest {
  group: string
  scriptId?: string
  x: number
  y: number
  anchor: HTMLElement | null
}

/**
 * Shared zoom-aware portaled context menu for a scenario group's live actions
 * (Runtime settings, Inputs, Open script, and optionally Adjust run).
 * Uses `data-escape-closes-menu` so Escape inside a parent modal closes only this menu.
 */
export function CommandGroupActionsMenu({
  request,
  onClose,
  onOpenGroupSettings,
  onEditScript,
  onAdjustRun,
  portalContainer,
}: {
  request: GroupActionsMenuRequest | null
  onClose: () => void
  onOpenGroupSettings?: (groupName: string, kind: GroupSettingsDialogKind) => void
  onEditScript?: (scriptId: string) => void
  onAdjustRun?: () => void
  portalContainer?: HTMLElement | null
}) {
  const [menuPos, setMenuPos] = useState<{ left: number; top: number } | null>(null)
  const menuRef = useRef<HTMLDivElement | null>(null)
  const firstMenuItemRef = useRef<HTMLButtonElement | null>(null)
  const anchorRef = useRef<HTMLElement | null>(null)
  const onCloseRef = useRef(onClose)
  anchorRef.current = request?.anchor ?? null
  onCloseRef.current = onClose
  const hasMenuActions = Boolean(request && (onOpenGroupSettings || (onEditScript && request.scriptId) || onAdjustRun))

  useLayoutEffect(() => {
    if (!hasMenuActions || !request) {
      setMenuPos(null)
      return undefined
    }
    const updatePosition = () => {
      const rect = menuRef.current?.getBoundingClientRect()
      const placed = placeAtPoint(
        { x: request.x, y: request.y },
        { width: rect?.width || 0, height: rect?.height || 0 },
      )
      const zoom = dashboardZoom()
      const next = { left: placed.left / zoom, top: placed.top / zoom }
      setMenuPos(current => (current && current.left === next.left && current.top === next.top ? current : next))
    }
    updatePosition()
    const rootStyleObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(updatePosition)
    if (rootStyleObserver) {
      rootStyleObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    }
    return () => rootStyleObserver?.disconnect()
  }, [hasMenuActions, request])

  useEffect(() => {
    if (!hasMenuActions || !request) return undefined
    firstMenuItemRef.current?.focus()
    const dismissOnOutsidePress = (event: MouseEvent) => {
      if (menuRef.current && event.target instanceof Node && !menuRef.current.contains(event.target)) {
        onCloseRef.current()
      }
    }
    const dismissOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopImmediatePropagation()
        onCloseRef.current()
        if (anchorRef.current?.isConnected) anchorRef.current.focus()
      }
    }
    const dismissOnViewportChange = (event?: Event) => {
      if (event?.type === 'scroll' && event.target instanceof Node && menuRef.current?.contains(event.target)) return
      onCloseRef.current()
    }
    window.addEventListener('mousedown', dismissOnOutsidePress)
    window.addEventListener('keydown', dismissOnEscape, true)
    window.addEventListener('resize', dismissOnViewportChange)
    window.addEventListener('scroll', dismissOnViewportChange, true)
    return () => {
      window.removeEventListener('mousedown', dismissOnOutsidePress)
      window.removeEventListener('keydown', dismissOnEscape, true)
      window.removeEventListener('resize', dismissOnViewportChange)
      window.removeEventListener('scroll', dismissOnViewportChange, true)
    }
  }, [hasMenuActions, request])

  if (!hasMenuActions || !request) return null

  const zoom = dashboardZoom()
  const initialPlaced = menuPos ?? (() => {
    const placed = placeAtPoint({ x: request.x, y: request.y }, { width: 0, height: 0 })
    return { left: placed.left / zoom, top: placed.top / zoom }
  })()

  const handleMenuKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    const items = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]') ?? [])
    if (items.length === 0) return
    const currentIndex = items.findIndex(item => item === document.activeElement)
    let nextIndex = -1
    if (event.key === 'ArrowDown') nextIndex = currentIndex < 0 ? 0 : (currentIndex + 1) % items.length
    else if (event.key === 'ArrowUp') nextIndex = currentIndex < 0 ? items.length - 1 : (currentIndex - 1 + items.length) % items.length
    else if (event.key === 'Home') nextIndex = 0
    else if (event.key === 'End') nextIndex = items.length - 1
    else if (event.key === 'Tab') {
      event.preventDefault()
      onCloseRef.current()
      if (anchorRef.current?.isConnected) anchorRef.current.focus()
      return
    }
    if (nextIndex >= 0) {
      event.preventDefault()
      items[nextIndex].focus()
    }
  }

  let assignedFirstRef = false
  const nextRef = () => {
    if (assignedFirstRef) return undefined
    assignedFirstRef = true
    return firstMenuItemRef
  }

  const nestedInDialog = Boolean(portalContainer && portalContainer !== document.body)

  return createPortal(
    <div
      ref={menuRef}
      className={`action-parameter-menu command-group-context-menu${nestedInDialog ? ' nested-in-dialog' : ''}`}
      role="menu"
      tabIndex={-1}
      data-escape-closes-menu=""
      aria-label={`${request.group} group actions`}
      style={{ left: initialPlaced.left, top: initialPlaced.top }}
      onKeyDown={handleMenuKeyDown}
    >
      <header className="panel-title" aria-hidden="true">{request.group}</header>
      {onOpenGroupSettings && (
        <>
          <button
            ref={nextRef()}
            type="button"
            className="btn btn-ghost"
            role="menuitem"
            onClick={() => {
              const group = request.group
              onClose()
              onOpenGroupSettings(group, 'runtime-settings')
            }}
          >
            Runtime settings
          </button>
          <button
            ref={nextRef()}
            type="button"
            className="btn btn-ghost"
            role="menuitem"
            onClick={() => {
              const group = request.group
              onClose()
              onOpenGroupSettings(group, 'parameters')
            }}
          >
            Inputs
          </button>
        </>
      )}
      {request.scriptId && onEditScript && (
        <button
          ref={nextRef()}
          type="button"
          className="btn btn-ghost"
          role="menuitem"
          onClick={() => {
            const scriptId = request.scriptId!
            onClose()
            onEditScript(scriptId)
          }}
        >
          Open script
        </button>
      )}
      {onAdjustRun && (
        <button
          ref={nextRef()}
          type="button"
          className="btn btn-ghost"
          role="menuitem"
          onClick={() => {
            onClose()
            onAdjustRun()
          }}
        >
          Adjust run
        </button>
      )}
    </div>,
    portalContainer || document.body,
  )
}
