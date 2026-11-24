import { createContext, createElement, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useApi } from '../hooks/useApi'
import type { StoredScript } from '../types'
import { BULK_MUTATION_CONCURRENCY, boundedAllSettled } from '../utils/boundedAllSettled'

export interface ScenarioScriptRef {
  id: string
  version?: string
  stored?: StoredScript
}

export interface ScenarioScriptDetailsResult {
  loading: boolean
  scripts: StoredScript[]
  scriptsById: Map<string, StoredScript>
  unavailable: number
}

interface CacheEntry {
  version?: string
  requestedVersion?: string
  refreshed?: boolean
  stored: StoredScript
}

interface ScriptDetailsCache {
  resolved: Map<string, CacheEntry>
  inFlight: Map<string, Promise<StoredScript | null>>
  epoch: Map<string, number>
  supersededStored: Map<string, WeakSet<StoredScript>>
}

function createScriptDetailsCache(): ScriptDetailsCache {
  return {
    resolved: new Map(),
    inFlight: new Map(),
    epoch: new Map(),
    supersededStored: new Map(),
  }
}

function bumpCacheEpoch(cache: ScriptDetailsCache, key: string): number {
  const next = (cache.epoch.get(key) ?? 0) + 1
  cache.epoch.set(key, next)
  return next
}

const ScriptDetailsCacheContext = createContext<ScriptDetailsCache | null>(null)

export function ScenarioScriptDetailsProvider({ children }: { children: ReactNode }) {
  const cacheRef = useRef<ScriptDetailsCache | null>(null)
  if (!cacheRef.current) {
    cacheRef.current = createScriptDetailsCache()
  }
  return createElement(ScriptDetailsCacheContext.Provider, { value: cacheRef.current }, children)
}

function cacheKey(projectId: string | undefined, scriptId: string): string {
  return `${projectId ?? ''}::${scriptId}`
}

function inFlightKey(projectId: string | undefined, ref: ScenarioScriptRef): string {
  return `${projectId ?? ''}::${ref.id}::${ref.version ?? ''}`
}

function markSupersededStored(cache: ScriptDetailsCache, key: string, stored?: StoredScript) {
  if (!stored) return
  let set = cache.supersededStored.get(key)
  if (!set) {
    set = new WeakSet()
    cache.supersededStored.set(key, set)
  }
  set.add(stored)
}

function isStoredSuperseded(cache: ScriptDetailsCache, key: string, stored?: StoredScript): boolean {
  return Boolean(stored && cache.supersededStored.get(key)?.has(stored))
}

function cacheHitForRef(cache: ScriptDetailsCache, projectId: string | undefined, ref: ScenarioScriptRef): StoredScript | null {
  const key = cacheKey(projectId, ref.id)
  const cached = cache.resolved.get(key)
  if (cached?.refreshed && cached.stored.script) {
    if (
      !ref.version
      || cached.version === ref.version
      || (cached.requestedVersion !== undefined && cached.requestedVersion === ref.version)
      || (!cached.version && !cached.requestedVersion)
    ) {
      return cached.stored
    }
    return null
  }
  if (ref.stored?.script && !isStoredSuperseded(cache, key, ref.stored)) return ref.stored
  if (!cached || !cached.stored.script) return null
  if (ref.version && cached.version && cached.version !== ref.version) return null
  return cached.stored
}

function dedupeRefs(refs: readonly ScenarioScriptRef[]): ScenarioScriptRef[] {
  const byId = new Map<string, ScenarioScriptRef>()
  for (const ref of refs) {
    if (!ref.id) continue
    const existing = byId.get(ref.id)
    if (!existing) {
      byId.set(ref.id, ref)
      continue
    }
    if (!existing.stored?.script && ref.stored?.script) {
      byId.set(ref.id, ref)
    } else if (!existing.version && ref.version) {
      byId.set(ref.id, { ...existing, version: ref.version })
    }
  }
  return [...byId.values()]
}

export function useScenarioScriptDetails(
  refs: readonly ScenarioScriptRef[],
  options?: { projectId?: string; refresh?: number },
): ScenarioScriptDetailsResult {
  const api = useApi()
  const contextCache = useContext(ScriptDetailsCacheContext)
  const localCacheRef = useRef<ScriptDetailsCache | null>(null)
  if (!contextCache && !localCacheRef.current) {
    localCacheRef.current = createScriptDetailsCache()
  }
  const cache = contextCache ?? localCacheRef.current!
  const projectId = options?.projectId
  const refresh = options?.refresh ?? 0

  const uniqueRefs = dedupeRefs(refs)
  const scope = JSON.stringify([
    projectId ?? '',
    uniqueRefs.map(ref => [ref.id, ref.version ?? '', Boolean(ref.stored?.script)]),
  ])

  const latestRef = useRef({ uniqueRefs, projectId })
  latestRef.current = { uniqueRefs, projectId }

  const handledRefreshRef = useRef(refresh)
  const refreshedKeysRef = useRef<{ refresh: number; keys: Set<string> }>({ refresh: 0, keys: new Set() })
  const [completed, setCompleted] = useState<{
    scope: string
    refresh: number
    scriptsById: Map<string, StoredScript>
    unavailable: number
  } | null>(null)
  const completedRef = useRef(completed)
  completedRef.current = completed

  const refreshPending = refresh > 0 && completed?.refresh !== refresh
  const syncHits = useMemo(() => {
    if (refreshPending) return null
    const map = new Map<string, StoredScript>()
    for (const ref of uniqueRefs) {
      const hit = cacheHitForRef(cache, projectId, ref)
      if (!hit) return null
      map.set(ref.id, hit)
    }
    return map
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cache, scope, refreshPending, completed])

  useEffect(() => {
    const { uniqueRefs: activeRefs, projectId: activeProject } = latestRef.current
    const isRefresh = refresh !== handledRefreshRef.current
    if (isRefresh) {
      handledRefreshRef.current = refresh
      const refreshedKeys = new Set<string>()
      for (const ref of activeRefs) {
        const key = cacheKey(activeProject, ref.id)
        refreshedKeys.add(key)
        markSupersededStored(cache, key, ref.stored)
        bumpCacheEpoch(cache, key)
        cache.resolved.delete(key)
        cache.inFlight.delete(inFlightKey(activeProject, ref))
      }
      refreshedKeysRef.current = { refresh, keys: refreshedKeys }
    }

    if (!isRefresh) {
      for (const ref of activeRefs) {
        const key = cacheKey(activeProject, ref.id)
        if (ref.stored?.script && !isStoredSuperseded(cache, key, ref.stored) && !cache.resolved.get(key)?.refreshed) {
          bumpCacheEpoch(cache, key)
          cache.resolved.set(key, {
            version: ref.version || ref.stored.version,
            requestedVersion: ref.version,
            stored: ref.stored,
          })
        }
      }
    }

    if (activeRefs.length === 0) {
      if (refresh > 0 && (completedRef.current?.refresh !== refresh || completedRef.current?.scope !== scope)) {
        setCompleted({ scope, refresh, scriptsById: new Map(), unavailable: 0 })
      }
      return undefined
    }

    const missing = activeRefs.filter(ref => isRefresh || !cacheHitForRef(cache, activeProject, ref))
    if (missing.length === 0 && !isRefresh) {
      if (refresh > 0 && (completedRef.current?.refresh !== refresh || completedRef.current?.scope !== scope)) {
        const hitMap = new Map<string, StoredScript>()
        for (const ref of activeRefs) {
          const hit = cacheHitForRef(cache, activeProject, ref)
          if (hit) hitMap.set(ref.id, hit)
        }
        setCompleted({ scope, refresh, scriptsById: hitMap, unavailable: 0 })
      }
      return undefined
    }

    let cancelled = false
    void (async () => {
      const results = await boundedAllSettled(
        missing,
        async (ref) => {
          const flight = inFlightKey(activeProject, ref)
          const existingFlight = !isRefresh ? cache.inFlight.get(flight) : undefined
          if (existingFlight) return existingFlight

          const key = cacheKey(activeProject, ref.id)
          const flightEpoch = bumpCacheEpoch(cache, key)
          let resolveFlight!: (value: StoredScript | null) => void
          const request = new Promise<StoredScript | null>((resolve) => {
            resolveFlight = resolve
          })
          cache.inFlight.set(flight, request)
          void (async () => {
            try {
              const refWasRefreshed = isRefresh
                || (refreshedKeysRef.current.refresh === refresh && refreshedKeysRef.current.keys.has(key))
              const useInline = !refWasRefreshed && ref.stored?.script && !isStoredSuperseded(cache, key, ref.stored)
              const detail = useInline ? ref.stored : await api.getScript(ref.id)
              if (detail?.script) {
                if ((cache.epoch.get(key) ?? 0) === flightEpoch) {
                  cache.resolved.set(key, {
                    version: detail.version || ref.version,
                    requestedVersion: ref.version,
                    refreshed: refWasRefreshed,
                    stored: detail,
                  })
                }
                resolveFlight(detail)
              } else {
                resolveFlight(null)
              }
            } catch {
              resolveFlight(null)
            } finally {
              if (cache.inFlight.get(flight) === request) {
                cache.inFlight.delete(flight)
              }
            }
          })()
          return request
        },
        BULK_MUTATION_CONCURRENCY,
      )

      if (cancelled) return

      const byId = new Map<string, StoredScript>()
      let unavailable = 0
      const fetchedById = new Map<string, StoredScript | null>()
      missing.forEach((ref, idx) => {
        const result = results[idx]
        fetchedById.set(ref.id, result.status === 'fulfilled' ? result.value : null)
      })

      for (const ref of activeRefs) {
        const resolved = fetchedById.has(ref.id)
          ? fetchedById.get(ref.id) ?? null
          : cacheHitForRef(cache, activeProject, ref)
        if (resolved?.script) {
          byId.set(ref.id, resolved)
        } else {
          unavailable++
        }
      }

      setCompleted({ scope, refresh, scriptsById: byId, unavailable })
    })()

    return () => { cancelled = true }
  }, [api, cache, scope, refresh])

  return useMemo(() => {
    if (uniqueRefs.length === 0) {
      return { loading: false, scripts: [], scriptsById: new Map(), unavailable: 0 }
    }
    if (completed && completed.scope === scope && completed.refresh === refresh) {
      return {
        loading: false,
        scripts: [...completed.scriptsById.values()],
        scriptsById: completed.scriptsById,
        unavailable: completed.unavailable,
      }
    }
    if (syncHits) {
      return {
        loading: false,
        scripts: [...syncHits.values()],
        scriptsById: syncHits,
        unavailable: 0,
      }
    }
    return {
      loading: true,
      scripts: [],
      scriptsById: new Map(),
      unavailable: 0,
    }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scope, refresh, syncHits, completed, refreshPending])
}
