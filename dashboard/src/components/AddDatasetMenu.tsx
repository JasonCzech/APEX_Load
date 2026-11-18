import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react'

import './ux/ux.css'

/**
 * "Add dataset": a menu of the two ways a script gets a dataset, rows stored
 * in the script or a link to a project data pool. With only one way offered
 * (no project to link from), the button does that one directly. The menu
 * opens in place (not on document.body), so it works inside a modal dialog's
 * focus trap; it follows the WAI-ARIA menu button pattern.
 */
export default function AddDatasetMenu({
  onNew,
  onLink,
  disabled = false,
  primary = false,
}: {
  onNew?: () => void
  onLink?: () => void
  disabled?: boolean
  primary?: boolean
}) {
  const menuId = useId()
  const wrapRef = useRef<HTMLSpanElement>(null)
  const buttonRef = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)

  // An outside press closes the menu; a press on the trigger is the trigger's own toggle.
  useEffect(() => {
    if (!open) return undefined
    const close = (event: MouseEvent) => {
      if (!(event.target instanceof Node) || !wrapRef.current?.contains(event.target)) setOpen(false)
    }
    document.addEventListener('mousedown', close)
    return () => document.removeEventListener('mousedown', close)
  }, [open])
  useEffect(() => {
    if (open) wrapRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]')?.focus()
  }, [open])

  if (!onNew && !onLink) return null
  const className = `btn btn-sm ${primary ? 'btn-primary' : 'btn-secondary'}`
  if (!onNew || !onLink) {
    return (
      <button type="button" className={className} disabled={disabled} onClick={() => (onNew || onLink)!()}>
        {onNew ? 'Add dataset' : 'Link a data pool…'}
      </button>
    )
  }

  const choose = (action: () => void) => {
    setOpen(false)
    action()
    // An action that opened nothing (refused, say) leaves focus on the trigger, not on the page.
    window.setTimeout(() => {
      const active = document.activeElement
      if (!active || active === document.body || !active.isConnected) buttonRef.current?.focus()
    }, 0)
  }
  const items = () => Array.from(wrapRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') || [])
  const onMenuKey = (event: KeyboardEvent<HTMLDivElement>) => {
    const list = items()
    const at = list.indexOf(document.activeElement as HTMLButtonElement)
    if (event.key === 'Escape') {
      event.preventDefault()
      setOpen(false)
      buttonRef.current?.focus()
    } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      const next = event.key === 'ArrowDown' ? (at + 1) % list.length : (at - 1 + list.length) % list.length
      list[next]?.focus()
    } else if (event.key === 'Home' || event.key === 'End') {
      event.preventDefault()
      list[event.key === 'Home' ? 0 : list.length - 1]?.focus()
    } else if (event.key === 'Tab') {
      setOpen(false)
    }
  }

  return (
    <span ref={wrapRef} className="add-dataset-menu" style={{ position: 'relative', display: 'inline-block' }}>
      <button
        ref={buttonRef}
        type="button"
        className={className}
        disabled={disabled}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        onClick={() => setOpen(value => !value)}
        onKeyDown={event => {
          if (event.key === 'ArrowDown' && !open) {
            event.preventDefault()
            setOpen(true)
          }
        }}
      >
        Add dataset
      </button>
      {open && (
        <div id={menuId} role="menu" tabIndex={-1} aria-label="Add dataset" className="ux-context-menu" data-escape-closes-menu="" style={{ position: 'absolute', top: '100%', left: 0, marginTop: 4 }} onKeyDown={onMenuKey}>
          <button type="button" role="menuitem" tabIndex={-1} className="ux-context-menu-item" onClick={() => choose(onNew)}>New dataset in this script</button>
          <button type="button" role="menuitem" tabIndex={-1} className="ux-context-menu-item" onClick={() => choose(onLink)}>Link a data pool…</button>
        </div>
      )}
    </span>
  )
}
