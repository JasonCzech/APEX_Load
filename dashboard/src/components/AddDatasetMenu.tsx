import { useEffect, useId, type KeyboardEvent } from 'react'

import { useAnchoredPopover } from './ux/useAnchoredPopover'
import './ux/ux.css'

/**
 * "Add dataset": a menu of the ways a script gets a dataset: rows stored in
 * the script, a link to a project data pool, or a live table. With only one
 * way offered (no project to link from), the button does that one directly. The menu
 * opens in place (not on document.body), so it works inside a modal dialog's
 * focus trap; fixed positioning from useAnchoredPopover keeps it unclipped by
 * overflow-hidden dialogs and clamped inside the viewport under zoom.
 */
export default function AddDatasetMenu({
  onNew,
  onLink,
  onLinkLiveTable,
  disabled = false,
  primary = false,
}: {
  onNew?: () => void
  onLink?: () => void
  onLinkLiveTable?: () => void
  disabled?: boolean
  primary?: boolean
}) {
  const menuId = useId()
  const { open, position, toggle, close, containerRef, triggerRef, panelRef } = useAnchoredPopover({ align: 'start' })

  useEffect(() => {
    if (open) panelRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]')?.focus()
  }, [open, panelRef])

  const actions = [
    onNew && { label: 'New dataset in this script', single: 'Add dataset', run: onNew },
    onLink && { label: 'Link a data pool…', single: 'Link a data pool…', run: onLink },
    onLinkLiveTable && { label: 'Link a live table…', single: 'Link a live table…', run: onLinkLiveTable },
  ].filter((action): action is { label: string; single: string; run: () => void } => Boolean(action))
  if (actions.length === 0) return null
  const className = `btn btn-sm ${primary ? 'btn-primary' : 'btn-secondary'}`
  if (actions.length === 1) {
    return (
      <button type="button" className={className} disabled={disabled} onClick={() => actions[0].run()}>
        {actions[0].single}
      </button>
    )
  }

  const choose = (action: () => void) => {
    close(false)
    action()
    // An action that opened nothing (refused, say) leaves focus on the trigger, not on the page.
    window.setTimeout(() => {
      const active = document.activeElement
      if (!active || active === document.body || !active.isConnected) triggerRef.current?.focus()
    }, 0)
  }
  const items = () => Array.from(panelRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') || [])
  const onMenuKey = (event: KeyboardEvent<HTMLDivElement>) => {
    const list = items()
    const at = list.indexOf(document.activeElement as HTMLButtonElement)
    if (event.key === 'Escape') {
      event.preventDefault()
      close(true)
    } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      const next = event.key === 'ArrowDown' ? (at + 1) % list.length : (at - 1 + list.length) % list.length
      list[next]?.focus()
    } else if (event.key === 'Home' || event.key === 'End') {
      event.preventDefault()
      list[event.key === 'Home' ? 0 : list.length - 1]?.focus()
    } else if (event.key === 'Tab') {
      close(false)
    }
  }

  return (
    <span ref={element => { containerRef.current = element }} className="add-dataset-menu" style={{ display: 'inline-block' }}>
      <button
        ref={triggerRef}
        type="button"
        className={className}
        disabled={disabled}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        onClick={toggle}
        onKeyDown={event => {
          if (event.key === 'ArrowDown' && !open) {
            event.preventDefault()
            toggle()
          }
        }}
      >
        Add dataset
      </button>
      {open && (
        <div
          ref={panelRef}
          id={menuId}
          role="menu"
          aria-label="Add dataset"
          tabIndex={-1}
          className="ux-context-menu"
          data-escape-closes-menu=""
          style={position || undefined}
          onKeyDown={onMenuKey}
        >
          {actions.map(action => (
            <button key={action.label} type="button" role="menuitem" tabIndex={-1} className="ux-context-menu-item" onClick={() => choose(action.run)}>
              <span className="ux-context-menu-label">{action.label}</span>
            </button>
          ))}
        </div>
      )}
    </span>
  )
}
