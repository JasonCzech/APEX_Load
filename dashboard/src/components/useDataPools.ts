import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { SharedDataPool } from '../types'
import { getErrorMessage } from '../utils/errorUtils'

export interface DataPoolsState {
  pools: SharedDataPool[]
  activePools: SharedDataPool[]
  loading: boolean
  error: string
  loaded: boolean
  refresh: () => Promise<SharedDataPool[]>
  nameOf: (poolId: string) => string | undefined
}

const CACHE_TTL_MS = 30_000
const EMPTY_POOLS: SharedDataPool[] = []

const cache = new Map<string, { pools: SharedDataPool[]; at: number; stale?: boolean }>()
const errors = new Map<string, string>()
const pending = new Map<string, Promise<SharedDataPool[]>>()
const listeners = new Map<string, Set<() => void>>()
const generation = new Map<string, number>()

function notify(projectId: string) {
  listeners.get(projectId)?.forEach(listener => listener())
}

/** Marks the cached data pools for a project stale and notifies active subscribers to reload. */
export function invalidateDataPools(projectId: string) {
  if (!projectId) return
  const existing = cache.get(projectId)
  if (existing) {
    // Keep the existing list visible while reloading, or if the reload fails.
    cache.set(projectId, { pools: existing.pools, at: 0, stale: true })
  }
  errors.delete(projectId)
  pending.delete(projectId)
  generation.set(projectId, (generation.get(projectId) ?? 0) + 1)
  notify(projectId)
}

async function loadDataPools(
  projectId: string,
  listDataPools: (projectId: string, includeArchived?: boolean) => Promise<{ data_pools?: SharedDataPool[] }>,
  force = false,
): Promise<SharedDataPool[]> {
  if (!force) {
    const inFlight = pending.get(projectId)
    if (inFlight) return inFlight
  } else {
    generation.set(projectId, (generation.get(projectId) ?? 0) + 1)
  }
  const gen = generation.get(projectId) ?? 0
  const currentRef: { request?: Promise<SharedDataPool[]> } = {}
  const request = (async () => {
    try {
      const response = await listDataPools(projectId, true)
      const pools = response.data_pools || []
      if ((generation.get(projectId) ?? 0) === gen) {
        cache.set(projectId, { pools, at: Date.now() })
        errors.delete(projectId)
      }
      return pools
    } catch (cause) {
      if ((generation.get(projectId) ?? 0) === gen) {
        errors.set(projectId, getErrorMessage(cause, 'Unable to load data pools.'))
      }
      return cache.get(projectId)?.pools ?? EMPTY_POOLS
    } finally {
      if (pending.get(projectId) === currentRef.request) pending.delete(projectId)
      notify(projectId)
    }
  })()
  currentRef.request = request
  pending.set(projectId, request)
  notify(projectId)
  return request
}

/** Shares project data pool fetches and cache invalidation across mounted consumers. */
export function useDataPools(projectId: string | undefined): DataPoolsState {
  const api = useMaybeApi()
  const { listDataPools: scriptListDataPools } = useScriptApi()
  const listDataPools = api?.listDataPools ?? scriptListDataPools
  const listDataPoolsRef = useRef(listDataPools)
  listDataPoolsRef.current = listDataPools

  const [, setTick] = useState(0)
  const bump = useCallback(() => setTick(value => value + 1), [])

  useEffect(() => {
    if (!projectId) return undefined
    let subscribers = listeners.get(projectId)
    if (!subscribers) {
      subscribers = new Set()
      listeners.set(projectId, subscribers)
    }
    subscribers.add(bump)
    return () => {
      const current = listeners.get(projectId)
      if (!current) return
      current.delete(bump)
      if (current.size === 0) {
        listeners.delete(projectId)
        queueMicrotask(() => {
          if (!listeners.has(projectId)) {
            cache.delete(projectId)
            errors.delete(projectId)
            pending.delete(projectId)
            generation.set(projectId, (generation.get(projectId) ?? 0) + 1)
          }
        })
      }
    }
  }, [bump, projectId])

  const cached = projectId ? cache.get(projectId) : undefined
  const error = projectId ? (errors.get(projectId) ?? '') : ''
  const inFlight = Boolean(projectId && pending.has(projectId))
  const isFresh = Boolean(cached && !cached.stale && Date.now() - cached.at < CACHE_TTL_MS)
  const gen = projectId ? (generation.get(projectId) ?? 0) : 0

  useEffect(() => {
    if (!projectId || isFresh || inFlight || error) return
    void loadDataPools(projectId, listDataPoolsRef.current)
  }, [error, gen, inFlight, isFresh, projectId])

  const refresh = useCallback(() => {
    if (!projectId) return Promise.resolve(EMPTY_POOLS)
    errors.delete(projectId)
    return loadDataPools(projectId, listDataPoolsRef.current, true)
  }, [projectId])

  const pools = cached?.pools ?? EMPTY_POOLS
  const loaded = Boolean(cached)
  const loading = Boolean(projectId && (inFlight || (!cached && !error)))
  const activePools = useMemo(() => pools.filter(pool => !pool.archived_at), [pools])
  const nameOf = useCallback((poolId: string) => pools.find(pool => pool.id === poolId)?.name, [pools])

  return useMemo(() => ({
    pools,
    activePools,
    loading,
    error,
    loaded,
    refresh,
    nameOf,
  }), [activePools, error, loaded, loading, nameOf, pools, refresh])
}
