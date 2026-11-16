import { useEffect, useState } from 'react'
import { useProjectLiveTablesApi } from '../hooks/api/useProjectLiveTablesApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { ProjectLiveTableView } from '../types/projectLiveTables'
import { getErrorMessage } from '../utils/errorUtils'

export interface ProjectLiveTablesState { tables: ProjectLiveTableView[]; loading: boolean; error?: string }

const NO_TABLES: ProjectLiveTableView[] = []

/**
 * A project's live tables, loaded while `enabled` (a binding uses one), and
 * again whenever `revision` changes (after the user may have created one).
 */
export function useProjectLiveTables(projectId: string | undefined, enabled: boolean, revision = 0): ProjectLiveTablesState {
  const maybeApi = useMaybeApi()
  const projectTablesApi = useProjectLiveTablesApi()
  const listProjectLiveTables = maybeApi?.listProjectLiveTables ?? projectTablesApi.listProjectLiveTables
  const [state, setState] = useState<ProjectLiveTablesState & { projectId?: string }>({ tables: [], loading: false })
  useEffect(() => {
    if (!enabled || !projectId) return undefined
    const abort = new AbortController()
    setState({ projectId, tables: [], loading: true })
    void listProjectLiveTables(projectId, { signal: abort.signal }).then(response => { if (!abort.signal.aborted) setState({ projectId, tables: response.tables, loading: false }) }).catch(cause => { if (!abort.signal.aborted) setState({ projectId, tables: [], loading: false, error: getErrorMessage(cause, 'Unable to load project live tables.') }) })
    return () => abort.abort()
  }, [listProjectLiveTables, projectId, enabled, revision])
  return state.projectId === projectId && enabled ? state : { tables: NO_TABLES, loading: Boolean(enabled && projectId) }
}
