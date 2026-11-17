import { useCallback, useEffect, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { SharedDataPool, SharedDataPoolRow } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { dataPoolColumns } from './linkedDatasetModel'

/** Rows the linked dataset view previews. */
export const LINKED_PREVIEW_ROWS = 5

/** The project of data with no project id, as the controller files it. */
const UNASSIGNED_PROJECT = 'unassigned'

export interface LinkedDataPoolLookup {
  /** The data pool id this answer is for. */
  poolId: string
  loading: boolean
  loaded: boolean
  error: string
  pool: SharedDataPool | null
  /** Every stored row, rows runs skip included. */
  rowCount: number | null
  columns: string[]
  preview: SharedDataPoolRow[]
  reload: () => void
}

type LookupState = Omit<LinkedDataPoolLookup, 'reload'>

const emptyState = (poolId: string, loading: boolean): LookupState => ({ poolId, loading, loaded: !loading, error: '', pool: null, rowCount: null, columns: [], preview: [] })

/** A read the viewer cannot see answers like one for a data pool that is not there. */
function isNotVisible(error: unknown): boolean {
  if (typeof error !== 'object' || error === null) return false
  const status = (error as { status?: unknown }).status
  return status === 404 || status === 403
}

const normalizedProject = (projectId: string | undefined) => (projectId || '').trim() || UNASSIGNED_PROJECT

/**
 * Reads the data pool a dataset links: the data pool itself (archived ones
 * included), its stored row count and the first rows. A data pool that no
 * longer exists, is in another project, or the viewer cannot see, ends loaded
 * with no pool. A new pool id, or refreshKey, starts a fresh read: nothing
 * of another data pool's answer is ever shown for this one.
 */
export function useLinkedDataPool(projectId: string | undefined, poolId: string | undefined, refreshKey = 0): LinkedDataPoolLookup {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const id = (poolId || '').trim()
  const [state, setState] = useState<LookupState>(() => emptyState(id, Boolean(id)))
  const [generation, setGeneration] = useState(0)
  const reload = useCallback(() => setGeneration(value => value + 1), [])

  useEffect(() => {
    if (!id) {
      setState(emptyState('', false))
      return
    }
    let cancelled = false
    setState(previous => (previous.poolId === id ? { ...previous, loading: true, error: '' } : emptyState(id, true)))
    getDataPool(id, { limit: LINKED_PREVIEW_ROWS })
      .then(response => {
        if (cancelled) return
        const pool = response.data_pool
        const inProject = Boolean(pool) && normalizedProject(pool.project_id) === normalizedProject(projectId)
        const rows = response.rows || []
        setState(inProject ? {
          poolId: id,
          loading: false,
          loaded: true,
          error: '',
          pool,
          rowCount: response.total ?? response.count ?? rows.length,
          columns: dataPoolColumns(pool, rows),
          preview: rows,
        } : emptyState(id, false))
      })
      .catch(error => {
        if (cancelled) return
        if (isNotVisible(error)) {
          setState(emptyState(id, false))
          return
        }
        setState({ ...emptyState(id, false), error: getErrorMessage(error, 'Could not load the data pool.') })
      })
    return () => {
      cancelled = true
    }
  }, [getDataPool, id, projectId, generation, refreshKey])

  // A render before the effect for a new id must not show the old answer.
  return { ...(state.poolId === id ? state : emptyState(id, Boolean(id))), reload }
}
