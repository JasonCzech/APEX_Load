import { ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { suspendPoolSessionOwner } from '../components/poolSessionOrphans'

import {
  DEV_VIEW_MODE_CHANGED_EVENT,
  DEV_VIEW_STORAGE_KEY,
  DevViewMode,
  readStoredDevViewMode,
  writeStoredDevViewMode,
} from './apiClient'
import { DevViewContext } from './useDevView'

export function DevViewProvider({ children }: { children: ReactNode }) {
  const [mode, setModeState] = useState<DevViewMode>(() => readStoredDevViewMode())
  const modeRef = useRef(mode)
  // Another preview persona: until its owner is known, nothing a script editor left behind is noted or given.
  const applyMode = useCallback(() => {
    const next = readStoredDevViewMode()
    if (next !== modeRef.current) suspendPoolSessionOwner()
    modeRef.current = next
    setModeState(next)
  }, [])

  const setMode = useCallback((nextMode: DevViewMode) => {
    writeStoredDevViewMode(nextMode)
    applyMode()
  }, [applyMode])

  useEffect(() => {
    const syncMode = applyMode
    const handleStorage = (event: StorageEvent) => {
      if (event.key === DEV_VIEW_STORAGE_KEY) {
        syncMode()
      }
    }
    window.addEventListener(DEV_VIEW_MODE_CHANGED_EVENT, syncMode)
    window.addEventListener('storage', handleStorage)
    return () => {
      window.removeEventListener(DEV_VIEW_MODE_CHANGED_EVENT, syncMode)
      window.removeEventListener('storage', handleStorage)
    }
  }, [applyMode])

  const value = useMemo(() => ({ mode, setMode }), [mode, setMode])
  return <DevViewContext.Provider value={value}>{children}</DevViewContext.Provider>
}
