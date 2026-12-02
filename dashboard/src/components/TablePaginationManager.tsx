import { useCallback, useEffect, useRef } from 'react'
import { usePersonalPreferences } from '../hooks/usePersonalPreferences'

const KNOWN_SCROLL_CONTAINER_SELECTOR = [
  '.table-viewport-wrap',
  '.data-grid-scroll',
  '.bc-matrix',
  '.bc-table-scroll',
  '.data-table',
  '.parameter-grid-wrap',
  '.run-archive-coverage-table',
  '.table-scroll',
  '.command-overview-table',
  '.har-studio-table-region',
  '.object-activity-table',
  '.report-table-viewport',
  '[class*="table-wrap"]',
  '[class*="table-scroll"]',
].join(', ')

const EXCLUDED_TABLE_SELECTOR = [
  '.sr-only',
  '.report-paper table',
  '.import-runtime-content .lr-table-wrap table',
  '.wf-headers table',
].join(', ')

function isEligibleForManagedViewport(table: HTMLTableElement): boolean {
  if (table.matches(EXCLUDED_TABLE_SELECTOR)) return false
  if (table.closest('.lr-table-wrap') && table.closest('.import-runtime-content')) return false
  if (table.closest(KNOWN_SCROLL_CONTAINER_SELECTOR)) return false
  const parent = table.parentElement
  return Boolean(parent && parent.tagName === 'DIV' && parent.children.length === 1)
}

/**
 * Coordinates fixed-viewport sizing across all dashboard tables without hiding
 * rows or injecting pagination toolbars. Also safely marks unstyled single-child
 * React `<div>` table parents so every table scrolls in a bounded viewport.
 */
export default function TablePaginationManager() {
  const [preferences] = usePersonalPreferences()
  const managedParentsRef = useRef(new Set<HTMLElement>())

  const clearManagedParent = useCallback((el: HTMLElement) => {
    if (el.dataset.tableViewport === 'managed') {
      delete el.dataset.tableViewport
    }
    managedParentsRef.current.delete(el)
  }, [])

  const scanTables = useCallback(() => {
    const nextManaged = new Set<HTMLElement>()
    document.querySelectorAll('table').forEach(node => {
      const table = node as HTMLTableElement
      if (!isEligibleForManagedViewport(table)) return
      const parent = table.parentElement
      if (!parent) return
      parent.dataset.tableViewport = 'managed'
      nextManaged.add(parent)
      managedParentsRef.current.add(parent)
    })

    Array.from(managedParentsRef.current).forEach(el => {
      if (!nextManaged.has(el) || !document.body.contains(el)) {
        clearManagedParent(el)
      }
    })
  }, [clearManagedParent])

  useEffect(() => {
    const height = preferences.tableRows === 25 ? '760px' : '440px'
    document.documentElement.dataset.tableRows = String(preferences.tableRows)
    document.documentElement.style.setProperty('--table-viewport-max-height', height)
    return () => {
      delete document.documentElement.dataset.tableRows
      document.documentElement.style.removeProperty('--table-viewport-max-height')
    }
  }, [preferences.tableRows])

  useEffect(() => {
    scanTables()
    const managedParents = managedParentsRef.current
    let rafId = 0
    const observer = new MutationObserver(mutations => {
      const ownMutation = mutations.every(
        m => m.type === 'attributes' && m.attributeName === 'data-table-viewport',
      )
      if (ownMutation) return
      cancelAnimationFrame(rafId)
      rafId = requestAnimationFrame(scanTables)
    })
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ['data-table-viewport'],
    })
    return () => {
      cancelAnimationFrame(rafId)
      observer.disconnect()
      Array.from(managedParents).forEach(el => {
        if (el.dataset.tableViewport === 'managed') {
          delete el.dataset.tableViewport
        }
      })
      managedParents.clear()
    }
  }, [scanTables])

  return null
}
