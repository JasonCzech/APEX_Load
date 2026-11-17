import { useEffect, useRef, useState } from 'react'
import { useProjectLiveTablesApi } from '../hooks/api/useProjectLiveTablesApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { ProjectLiveTableView } from '../types/projectLiveTables'
import { getErrorMessage } from '../utils/errorUtils'
import { onProjectLiveTablesChanged } from './projectLiveTablesEvents'

export interface ProjectLiveTablesState { tables: ProjectLiveTableView[]; loading: boolean; error?: string }

const NO_TABLES: ProjectLiveTableView[] = []

/**
 * A project's live tables, loaded while `enabled` (a binding uses one), and
 * again whenever Test data announces that the project's tables changed. A
 * reload keeps the tables already shown instead of going back to loading.
 */
export function useProjectLiveTables(projectId: string | undefined, enabled: boolean): ProjectLiveTablesState {
  const maybeApi = useMaybeApi()
  const projectTablesApi = useProjectLiveTablesApi()
  const listProjectLiveTables = maybeApi?.listProjectLiveTables ?? projectTablesApi.listProjectLiveTables
  const [state, setState] = useState<ProjectLiveTablesState & { projectId?: string }>({ tables: [], loading: false })
  const [changes, setChanges] = useState(0)
  const loadedChanges = useRef(changes)
  useEffect(() => {
    if (!enabled || !projectId) return undefined
    return onProjectLiveTablesChanged(changed => { if (changed === projectId) setChanges(value => value + 1) })
  }, [enabled, projectId])
  useEffect(() => {
    if (!enabled || !projectId) return undefined
    const abort = new AbortController()
    // Only a reload Test data announced keeps the tables on screen; a list that
    // was switched off and on again, or another project, starts from loading.
    const announced = loadedChanges.current !== changes
    loadedChanges.current = changes
    setState(current => announced && current.projectId === projectId && !current.loading ? current : { projectId, tables: [], loading: true })
    void listProjectLiveTables(projectId, { signal: abort.signal }).then(response => { if (!abort.signal.aborted) setState({ projectId, tables: response.tables, loading: false }) }).catch(cause => { if (!abort.signal.aborted) setState(current => ({ projectId, tables: current.projectId === projectId ? current.tables : [], loading: false, error: getErrorMessage(cause, 'Unable to load project live tables.') })) })
    return () => abort.abort()
  }, [listProjectLiveTables, projectId, enabled, changes])
  return state.projectId === projectId && enabled ? state : { tables: NO_TABLES, loading: Boolean(enabled && projectId) }
}
