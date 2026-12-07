import { useEffect, useState } from 'react'

import { request } from '../../hooks/apiClient'
import type { DashboardAuthEffectiveAccess } from '../../types/auth'
import { isEffectiveOperationAllowed } from '../../utils/authAccessUtils'

/**
 * Whether the signed-in user may edit runs of `projectId` (manage_tests in
 * that project), read from the controller's effective access for the run's
 * own project rather than the project the app has active: a run opened from
 * a link may belong to another project. False until the answer arrives, and
 * on any failure, so the page never offers a save the controller refuses.
 */
export function useRunProjectCanManageTests(projectId: string | undefined): boolean {
  const [allowed, setAllowed] = useState<{ projectId: string; value: boolean } | null>(null)
  useEffect(() => {
    if (!projectId) return undefined
    const abort = new AbortController()
    request<DashboardAuthEffectiveAccess>(`/auth/effective-access?project_id=${encodeURIComponent(projectId)}`, { signal: abort.signal, silent: true })
      .then(response => {
        if (!abort.signal.aborted) setAllowed({ projectId, value: isEffectiveOperationAllowed(response?.resources ?? [], 'manage_tests', false) })
      })
      .catch(() => {
        if (!abort.signal.aborted) setAllowed({ projectId, value: false })
      })
    return () => abort.abort()
  }, [projectId])
  return Boolean(projectId) && allowed !== null && allowed.projectId === projectId && allowed.value
}
