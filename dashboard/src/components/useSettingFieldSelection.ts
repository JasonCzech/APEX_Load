import { useCallback, useEffect, useRef } from 'react'
import { resolveSettingFieldFromEventTarget, type SelectedSettingTarget } from './settingsHelpCatalog'

/**
 * Delegates focus and click events inside a Settings `.settings-main` panel to
 * identify the active setting field without adding interactive JSX props on a
 * non-interactive container element.
 */
export function useSettingFieldSelection(
  onSelect: (target: SelectedSettingTarget) => void,
  fieldIdPrefix = '',
) {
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
      const resolved = resolveSettingFieldFromEventTarget(event.target, fieldIdPrefix)
      if (resolved) {
        onSelectRef.current(resolved)
      }
    }

    // Attach to ownerDocument when connected so React 18's root delegation
    // processes controlled input clicks/changes before we select field help.
    listenerRoot.addEventListener('focusin', handleEvent)
    listenerRoot.addEventListener('click', handleEvent)
    cleanupRef.current = () => {
      listenerRoot.removeEventListener('focusin', handleEvent)
      listenerRoot.removeEventListener('click', handleEvent)
    }
  }, [fieldIdPrefix])

  return { callbackRef, elementRef }
}
