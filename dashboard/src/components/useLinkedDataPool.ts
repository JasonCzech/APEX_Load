import { useCallback, useEffect, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { DataPoolRunColumns, SharedDataPool, SharedDataPoolRow } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { runColumnFacts, type RunColumnFacts } from './linkedDatasetModel'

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
  /** What a run reads of the data pool's columns; null until the data pool is read. */
  facts: RunColumnFacts | null
  /** The columns a run reads (facts.columns), or none before a read. */
  columns: string[]
  preview: SharedDataPoolRow[]
  reload: () => void
}

type LookupState = Omit<LinkedDataPoolLookup, 'reload'>

const emptyState = (poolId: string, loading: boolean): LookupState => ({ poolId, loading, loaded: !loading, error: '', pool: null, rowCount: null, facts: null, columns: [], preview: [] })

/** A read the viewer cannot see answers like one for a data pool that is not there. */
function isNotVisible(error: unknown): boolean {
  if (typeof error !== 'object' || error === null) return false
  const status = (error as { status?: unknown }).status
  return status === 404 || status === 403
}

export const normalizedProject = (projectId: string | null | undefined) => (projectId || '').trim() || UNASSIGNED_PROJECT

export type PreviewResponse = { data_pool: SharedDataPool; rows?: SharedDataPoolRow[]; total?: number; count?: number; run_columns?: DataPoolRunColumns }
type PreviewReader = (id: string, page: { limit: number; runColumns?: boolean }) => Promise<PreviewResponse>

/** A finished read of a linked data pool; a higher seq started later. */
export interface LinkedDataPoolRead {
  response: PreviewResponse
  seq: number
}

/** A read of a data pool in this project: the data pool, its row count, preview and run columns. */
export function linkedPoolRead(response: PreviewResponse, projectId: string | null | undefined): { pool: SharedDataPool; rowCount: number; facts: RunColumnFacts; preview: SharedDataPoolRow[] } | null {
  const pool = response.data_pool
  if (!pool || normalizedProject(pool.project_id) !== normalizedProject(projectId)) return null
  const rows = response.rows || []
  const rowCount = response.total ?? response.count ?? rows.length
  return { pool, rowCount, facts: runColumnFacts(pool, rows, rowCount, response.run_columns), preview: rows }
}

let readSequence = 0
// Reads in flight, per API client and per read key, so the linked dataset
// view and the editor's reference scope share one request for a data pool.
const inFlight = new WeakMap<PreviewReader, Map<string, Promise<LinkedDataPoolRead>>>()
// Finished reads, per API client and read key, so a view that mounts again,
// the reference scope and the link dialog reuse a scan instead of repeating
// it. A refresh key or reload changes the key; a failure is never kept; an
// answer older than this is read again.
const COMPLETED_READ_TTL_MS = 30_000
const completed = new WeakMap<PreviewReader, Map<string, { read: LinkedDataPoolRead; at: number }>>()
const trackedReaders = new Set<PreviewReader>()

/** Forgets every finished and pending read (tests start each case from nothing). */
export function clearLinkedDataPoolReads(): void {
  for (const reader of trackedReaders) {
    completed.get(reader)?.clear()
    inFlight.get(reader)?.clear()
  }
  trackedReaders.clear()
  reloads.clear()
}
// Each data pool's reload count, part of the read key the view and the
// reference scope share, so a Try again in the view is the read both use.
const reloads = new Map<string, number>()

// The seq of each failed read, so a failure never undoes a later success.
const failedSeqs = new WeakMap<object, number>()

/** The seq of a failed read's error, when it came from readLinkedDataPoolPreview. */
export function linkedReadErrorSeq(error: unknown): number | undefined {
  return typeof error === 'object' && error !== null ? failedSeqs.get(error) : undefined
}

type ReloadListener = (poolId: string) => void
const reloadListeners = new Set<ReloadListener>()

/**
 * Reads a data pool again everywhere it is shown (its linked dataset view and
 * the reference scope), after this editor changed it (a column was added).
 */
export function reloadLinkedDataPool(poolId: string): void {
  const id = poolId.trim()
  if (!id) return
  reloads.set(id, (reloads.get(id) ?? 0) + 1)
  reloadListeners.forEach(listener => listener(id))
}

/** Hears reloadLinkedDataPool for any data pool. */
export function onLinkedDataPoolReload(listener: ReloadListener): () => void {
  reloadListeners.add(listener)
  return () => { reloadListeners.delete(listener) }
}

type ReadListener = (reader: PreviewReader, poolId: string, read: LinkedDataPoolRead) => void
const readListeners = new Set<ReadListener>()

/**
 * Hears every successful read of a linked data pool, once per request, so a
 * reload in the linked dataset view also refreshes what the reference scope
 * knows. A listener keeps the highest seq it applied and ignores lower ones.
 */
export function onLinkedDataPoolRead(listener: ReadListener): () => void {
  readListeners.add(listener)
  return () => { readListeners.delete(listener) }
}

/** The read key of a data pool for a refresh key: the same in the view and the reference scope. */
export function linkedReadKey(poolId: string, refreshKey: number): string {
  return `${refreshKey}.${reloads.get(poolId) ?? 0}`
}

/**
 * Reads a data pool, its first rows and its run columns, sharing a read
 * already in flight for the same data pool and key.
 */
export function readLinkedDataPoolPreview(getDataPool: PreviewReader, poolId: string, key: string): Promise<LinkedDataPoolRead> {
  let reads = inFlight.get(getDataPool)
  if (!reads) {
    reads = new Map()
    inFlight.set(getDataPool, reads)
  }
  const readKey = `${poolId}\n${key}`
  const existing = reads.get(readKey)
  if (existing) return existing
  trackedReaders.add(getDataPool)
  let finished = completed.get(getDataPool)
  if (!finished) {
    finished = new Map()
    completed.set(getDataPool, finished)
  }
  const done = finished.get(readKey)
  if (done && Date.now() - done.at < COMPLETED_READ_TTL_MS) return Promise.resolve(done.read)
  const store = finished
  const seq = ++readSequence
  const request = getDataPool(poolId, { limit: LINKED_PREVIEW_ROWS, runColumns: true })
    .then(response => {
      const read = { response, seq }
      // Keep this data pool's latest finished read only.
      for (const cached of [...store.keys()]) if (cached.startsWith(`${poolId}\n`)) store.delete(cached)
      store.set(readKey, { read, at: Date.now() })
      readListeners.forEach(listener => listener(getDataPool, poolId, read))
      return read
    }, (error: unknown) => {
      if (typeof error === 'object' && error !== null) failedSeqs.set(error, seq)
      throw error
    })
    .finally(() => {
      if (reads.get(readKey) === request) reads.delete(readKey)
    })
  reads.set(readKey, request)
  return request
}

/**
 * Reads the data pool a dataset links: the data pool itself (archived ones
 * included), its stored row count, the first rows and what a run reads of
 * its columns. A data pool that no longer exists, is in another project, or
 * the viewer cannot see, ends loaded with no pool. A new pool id, refreshKey
 * or reload starts a fresh read: nothing of another data pool's answer is
 * ever shown for this one.
 */
export function useLinkedDataPool(projectId: string | undefined, poolId: string | undefined, refreshKey = 0): LinkedDataPoolLookup {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const id = (poolId || '').trim()
  const [state, setState] = useState<LookupState>(() => emptyState(id, Boolean(id)))
  const [generation, setGeneration] = useState(0)
  const reload = useCallback(() => {
    if (id) reloads.set(id, (reloads.get(id) ?? 0) + 1)
    setGeneration(value => value + 1)
  }, [id])
  // Another view changed this data pool: read it again.
  useEffect(() => onLinkedDataPoolReload(changed => { if (changed === id) setGeneration(value => value + 1) }), [id])

  useEffect(() => {
    if (!id) {
      setState(emptyState('', false))
      return
    }
    let cancelled = false
    setState(previous => (previous.poolId === id ? { ...previous, loading: true, error: '' } : emptyState(id, true)))
    readLinkedDataPoolPreview(getDataPool, id, linkedReadKey(id, refreshKey))
      .then(({ response }) => {
        if (cancelled) return
        const read = linkedPoolRead(response, projectId)
        setState(read ? { poolId: id, loading: false, loaded: true, error: '', ...read, columns: read.facts.columns } : emptyState(id, false))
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
