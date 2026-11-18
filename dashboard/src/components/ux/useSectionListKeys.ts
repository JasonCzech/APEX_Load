import { useCallback, useEffect, useRef } from 'react'

const ITEM_SELECTOR = 'button, a[href], summary'
const NEXT_KEYS = new Set(['ArrowDown', 'ArrowRight'])
const PREVIOUS_KEYS = new Set(['ArrowUp', 'ArrowLeft'])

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
export function useSectionListKeys() {
  const rootRef = useRef<HTMLElement | null>(null)
  const ref = useCallback((element: HTMLElement | null) => {
    rootRef.current?.removeEventListener('keydown', handleKeyDown)
    rootRef.current?.removeEventListener('toggle', handleToggle, true)
    rootRef.current = element
    element?.addEventListener('keydown', handleKeyDown)
    element?.addEventListener('toggle', handleToggle, true)
  }, [])

  // Re-applied after every render so entries added by search or permissions
  // join the roving set; the current entry (or the first) keeps the Tab stop.
  useEffect(() => {
    const root = rootRef.current
    if (!root) return
    syncRovingStop(root)
  })

  return ref
}
