import { useEffect, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { LinkedReplayPool, LinkedReplayPools } from './linkedDataPoolReplay'

/** The project of data with no project id, as the controller files it. */
const UNASSIGNED_PROJECT = 'unassigned'

const normalizedProject = (projectId: string | undefined) => (projectId || '').trim() || UNASSIGNED_PROJECT

function notVisible(error: unknown): boolean {
  const status = typeof error === 'object' && error !== null ? (error as { status?: unknown }).status : undefined
  return status === 404 || status === 403
}

/**
 * Reads each data pool the script's links name, for the replay preflight:
 * its name, whether it is archived and how many rows a run reads (rows runs
 * skip left out). A data pool that is gone, in another project or not visible
 * reads as null; one whose read failed is left out, so the controller judges
 * it. A new refreshKey reads them again, so a restored or refilled data pool
 * is not refused from an old read. Undefined until the reads finish.
 */
export function useLinkedReplayDataPools(projectId: string | undefined, poolIds: readonly string[], refreshKey = 0): LinkedReplayPools | undefined {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const idsKey = poolIds.join('\n')
  const [state, setState] = useState<{ key: string; pools: LinkedReplayPools } | null>(null)
  // A refresh keeps showing the last reads for the same links until it lands.
  const scope = `${normalizedProject(projectId)}\n${idsKey}`

  useEffect(() => {
    const ids = idsKey ? idsKey.split('\n') : []
    if (ids.length === 0) return undefined
    let cancelled = false
    void Promise.all(ids.map(async (id): Promise<[string, LinkedReplayPool | null | undefined]> => {
      try {
        const response = await getDataPool(id, { limit: 1, activeTotal: true })
        const pool = response.data_pool
        if (!pool || normalizedProject(pool.project_id) !== normalizedProject(projectId)) return [id, null]
        return [id, { name: pool.name, archived: Boolean(pool.archived_at), activeRows: typeof response.active_total === 'number' ? response.active_total : null }]
      } catch (error) {
        return [id, notVisible(error) ? null : undefined]
      }
    })).then(entries => {
      if (cancelled) return
      const pools = new Map<string, LinkedReplayPool | null>()
      for (const [id, pool] of entries) if (pool !== undefined) pools.set(id, pool)
      setState({ key: scope, pools })
    })
    return () => {
      cancelled = true
    }
  }, [getDataPool, idsKey, projectId, refreshKey, scope])

  if (!idsKey) return undefined
  // A read for other links or another project is never shown.
  return state?.key === scope ? state.pools : undefined
}
