import { useCallback, useEffect, useRef } from 'react'

// useListFocus moves the focus on when a button of a list goes with its entry.
// Entries, and the lists' headings, name themselves in data-list-focus. next says
// which take the focus once the lists are read again (read changes): the first of
// them still there. Only the focus that a disabled or removed button left behind is
// moved, never that of somebody who went on to something else meanwhile.
export function useListFocus<Root extends HTMLElement>(read: unknown) {
  const rootRef = useRef<Root>(null)
  const waiting = useRef<string[] | null>(null)
  const entry = useCallback((id: string) => Array.from(rootRef.current?.querySelectorAll<HTMLElement>('[data-list-focus]') || []).find(el => el.dataset.listFocus === id), [])
  const focus = useCallback((ids: string[]) => {
    const active = document.activeElement
    if (active && active !== document.body && !(rootRef.current?.contains(active) && active.closest('[data-list-focus]'))) return
    for (const id of ids) {
      const target = entry(id)
      if (target) return target.focus()
    }
  }, [entry])
  const next = useCallback((ids: string[] | null) => { waiting.current = ids }, [])
  useEffect(() => {
    const ids = waiting.current
    waiting.current = null
    if (ids) focus(ids)
  }, [focus, read])
  return { rootRef, entry, focus, next }
}

// fromEntry names the entries of a list from one on, and then the list's heading.
export const fromEntry = (ids: string[], id: string, heading: string) => [...ids.slice(ids.indexOf(id)), heading]
