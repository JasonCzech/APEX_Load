import { useEffect, useState } from 'react'
import { useApi } from '../hooks/useApi'
import { isEffectiveOperationAllowed } from '../utils/authAccessUtils'

/** Whether the viewer may create data pools in the project: unknown until the access check answers. */
export type DataPoolManageAccess = 'unknown' | 'allowed' | 'denied'

/** The viewer's data pool management access in the project; a failed check reads as denied. */
export function useDataPoolManageAccess(projectId: string | undefined): DataPoolManageAccess {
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

  if (!projectId || typeof api?.getAuthEffectiveAccess !== 'function') return 'denied'
  if (allowedState?.projectId !== projectId) return 'unknown'
  return allowedState.allowed ? 'allowed' : 'denied'
}

/** Whether the viewer may create data pools in the project; false until known and on failure. */
export function useCanManageDataPools(projectId: string | undefined): boolean {
  return useDataPoolManageAccess(projectId) === 'allowed'
}
