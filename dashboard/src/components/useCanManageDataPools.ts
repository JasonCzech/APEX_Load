import { useCallback, useEffect, useState } from 'react'
import { useApi } from '../hooks/useApi'
import { isEffectiveOperationAllowed } from '../utils/authAccessUtils'

/**
 * Whether the viewer may create data pools in the project: unknown until the
 * access check answers, failed when it could not be checked (never read as a
 * refusal: the viewer is offered a retry).
 */
export type DataPoolManageAccess = 'unknown' | 'allowed' | 'denied' | 'failed'

/** Why an action that changes data pools cannot start now, for each access answer but allowed. */
export const DATA_POOL_ACCESS_REASON: Record<Exclude<DataPoolManageAccess, 'allowed'>, string> = {
  unknown: 'Checking permission…',
  denied: 'This needs the manage data pools permission.',
  failed: 'Could not check whether you can manage data pools.',
}

/** The viewer's data pool management access in the project, and a retry for a failed check. */
export function useDataPoolManageAccessState(projectId: string | undefined): { access: DataPoolManageAccess; retry: () => void } {
  const api = useApi()
  const [answer, setAnswer] = useState<{ projectId: string; attempt: number; access: 'allowed' | 'denied' | 'failed' } | null>(null)
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => setAttempt(value => value + 1), [])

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
        setAnswer({ projectId, attempt, access: allowed ? 'allowed' : 'denied' })
      })
      .catch(() => {
        if (!cancelled) setAnswer({ projectId, attempt, access: 'failed' })
      })
    return () => {
      cancelled = true
    }
  }, [api, attempt, projectId])

  if (!projectId || typeof api?.getAuthEffectiveAccess !== 'function') return { access: 'denied', retry }
  // A retry shows "checking" until it answers.
  if (answer?.projectId !== projectId || answer.attempt !== attempt) return { access: 'unknown', retry }
  return { access: answer.access, retry }
}

/** The viewer's data pool management access in the project. */
export function useDataPoolManageAccess(projectId: string | undefined): DataPoolManageAccess {
  return useDataPoolManageAccessState(projectId).access
}

/** Whether the viewer may create data pools in the project; false until known and when the check failed. */
export function useCanManageDataPools(projectId: string | undefined): boolean {
  return useDataPoolManageAccess(projectId) === 'allowed'
}
