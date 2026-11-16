import { useCallback, useEffect, useRef, useState } from 'react'
import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'

/**
 * Tracks the currently inspected runtime setting field and canonical group
 * for the Author -> Runtime settings Help companion rail, clearing stale field
 * selection when switching scripts or leaving the Runtime settings tab.
 */
export function useRuntimeSettingsCompanionState(resetKey: string, isActive: boolean) {
  const [selectedFieldPath, setSelectedFieldPath] = useState<string | null>(null)
  const [activeGroupId, setActiveGroupId] = useState<CanonicalRuntimeGroupId | undefined>(undefined)
  const previousResetKeyRef = useRef(resetKey)

  useEffect(() => {
    if (previousResetKeyRef.current !== resetKey) {
      previousResetKeyRef.current = resetKey
      setSelectedFieldPath(null)
      setActiveGroupId(undefined)
    }
  }, [resetKey])

  useEffect(() => {
    if (!isActive) {
      setSelectedFieldPath(null)
    }
  }, [isActive])

  const clearSelectedField = useCallback(() => setSelectedFieldPath(null), [])

  return {
    selectedFieldPath,
    setSelectedFieldPath,
    clearSelectedField,
    activeGroupId,
    setActiveGroupId,
  }
}
