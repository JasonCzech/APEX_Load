import { useEffect, useState } from 'react'
import { useApi } from '../hooks/useApi'
import { isEffectiveOperationAllowed } from '../utils/authAccessUtils'

/** Whether the viewer may create data pools in the project; false until known and on failure. */
export function useCanManageDataPools(projectId: string | undefined): boolean {
  const api = useApi()
  const [allowedState, setAllowedState] = useState<{ projectId: string; allowed: boolean } | null>(null)

  useEffect(() => {
    if (!projectId || typeof api?.getAuthEffectiveAccess !== 'function') {
      return
    }
    let cancelled = false
    api
      .getAuthEffectiveAccess(projectId)
      .then(response => {
        if (cancelled) return
        const allowed = isEffectiveOperationAllowed(response.resources || [], 'manage_data_pools', false)
        setAllowedState({ projectId, allowed })
      })
      .catch(() => {
        if (!cancelled) {
          setAllowedState({ projectId, allowed: false })
        }
      })
    return () => {
      cancelled = true
    }
  }, [api, projectId])

  if (!projectId) return false
  return allowedState?.projectId === projectId ? allowedState.allowed : false
}
