import { useCallback, useEffect, useRef, useState } from 'react'
import { readStoredString, writeStoredString } from '../../utils/browserStorage'

export interface WorkspaceHelpTopicTarget {
  key: string
}

export function resolveHelpTopicFromEventTarget(target: EventTarget | null): WorkspaceHelpTopicTarget | null {
  if (!(target instanceof Element)) return null
  const host = target.closest<HTMLElement>('[data-help-topic]')
  const key = host?.dataset.helpTopic?.trim()
  return key ? { key } : null
}

/**
 * Delegates focusin and click events inside a workspace companion layout container
 * using data-help-topic attributes, with zero dependency on Settings catalogs.
 */
export function useWorkspaceHelpSelection(onSelect: (target: WorkspaceHelpTopicTarget) => void) {
  const elementRef = useRef<HTMLDivElement | null>(null)
  const onSelectRef = useRef(onSelect)
  useEffect(() => {
    onSelectRef.current = onSelect
  }, [onSelect])

  const cleanupRef = useRef<(() => void) | null>(null)

  const callbackRef = useCallback((element: HTMLDivElement | null) => {
    cleanupRef.current?.()
    cleanupRef.current = null
    elementRef.current = element
    if (!element) return

    const listenerRoot: Document | HTMLDivElement = element.isConnected ? element.ownerDocument : element
    const handleEvent = (event: Event) => {
      if (!(event.target instanceof Node) || !element.contains(event.target)) return
      const resolved = resolveHelpTopicFromEventTarget(event.target)
      if (resolved) {
        onSelectRef.current(resolved)
      }
    }

    listenerRoot.addEventListener('focusin', handleEvent)
    listenerRoot.addEventListener('click', handleEvent)
    cleanupRef.current = () => {
      listenerRoot.removeEventListener('focusin', handleEvent)
      listenerRoot.removeEventListener('click', handleEvent)
    }
  }, [])

  return { callbackRef, elementRef }
}

/** Persists collapse state and focus triggers for a page's WorkspaceCompanionRail. */
export function useWorkspaceCompanionRailState(storagePrefix: string) {
  const collapsedKey = `${storagePrefix}.rightRailCollapsed`
  const [collapsed, setCollapsed] = useState(() => readStoredString(collapsedKey) === 'true')
  const [detailsFocusTrigger, setDetailsFocusTrigger] = useState(0)
  const [helpFocusTrigger, setHelpFocusTrigger] = useState(0)

  const toggleCollapsed = useCallback(() => {
    setCollapsed(previous => {
      const next = !previous
      writeStoredString(collapsedKey, String(next))
      return next
    })
  }, [collapsedKey])

  const openDetails = useCallback(() => {
    setCollapsed(previous => {
      if (previous) writeStoredString(collapsedKey, 'false')
      return false
    })
    setDetailsFocusTrigger(count => count + 1)
  }, [collapsedKey])

  const openHelp = useCallback(() => {
    setCollapsed(previous => {
      if (previous) writeStoredString(collapsedKey, 'false')
      return false
    })
    setHelpFocusTrigger(count => count + 1)
  }, [collapsedKey])

  return {
    collapsed,
    toggleCollapsed,
    detailsFocusTrigger,
    helpFocusTrigger,
    openDetails,
    openHelp,
  }
}
