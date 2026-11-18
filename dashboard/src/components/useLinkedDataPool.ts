import { useCallback, useEffect, useMemo, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { DataPoolRunColumns, SharedDataPool, SharedDataPoolRow } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import type { ReplayPreflight, ScriptDefinition } from '../types/scripts'
import { linkedReplayPoolIds, linkedReplayReads, withLinkedDataPoolChecks, withoutRereadLinkedDataPoolChecks, type LinkedReplayPool, type LinkedReplayPools } from './linkedDataPoolReplay'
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

// One sequence orders every read and every request for a fresh one (a refresh
// key, a reload), whoever asks: a read answers a request only when it started
// after it, so two sources of refresh can never be mistaken for one another.
let readSequence = 0

/**
 * Asks for linked data pools to be read again (Test data closed, Checks &
 * readiness opened, a Recheck): the next point in the read sequence, to pass
 * on as a refresh key. Only a read that started after it answers.
 */
export function nextLinkedDataPoolRefresh(): number {
  return ++readSequence
}

// The read in flight, per API client and data pool, so the linked dataset
// view and the editor's reference scope share one request for a data pool.
const inFlight = new WeakMap<PreviewReader, Map<string, { seq: number; request: Promise<LinkedDataPoolRead> }>>()
// The latest finished read, per API client and data pool, so a view that
// mounts again, the reference scope and the link dialog reuse a scan instead
// of repeating it. It never answers a refresh or reload requested after it
// started; a failure is never kept; an answer older than this is read again.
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
// Where in the read sequence each data pool was last reloaded, so a Try again
// in the view is the read the view and the reference scope both use.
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
  reloads.set(id, ++readSequence)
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

/**
 * The point in the read sequence a read of a data pool must have started
 * after, for a refresh key (0, or one from nextLinkedDataPoolRefresh): the
 * later of the refresh and the data pool's last reload. The same in the view
 * and the reference scope, so they share the read.
 */
export function linkedReadAfter(poolId: string, refreshKey: number): number {
  return Math.max(refreshKey, reloads.get(poolId) ?? 0)
}

/**
 * Reads a data pool, its first rows and its run columns. A read of the same
 * data pool that started after `after` (linkedReadAfter) answers instead of a
 * new request: one still in flight, or one that finished a moment ago. A read
 * that started at or before it never does.
 */
export function readLinkedDataPoolPreview(getDataPool: PreviewReader, poolId: string, after = 0): Promise<LinkedDataPoolRead> {
  let reads = inFlight.get(getDataPool)
  if (!reads) {
    reads = new Map()
    inFlight.set(getDataPool, reads)
  }
  const pending = reads.get(poolId)
  if (pending && pending.seq > after) return pending.request
  trackedReaders.add(getDataPool)
  let finished = completed.get(getDataPool)
  if (!finished) {
    finished = new Map()
    completed.set(getDataPool, finished)
  }
  const done = finished.get(poolId)
  if (done && done.read.seq > after && Date.now() - done.at < COMPLETED_READ_TTL_MS) return Promise.resolve(done.read)
  const store = finished
  const pendingReads = reads
  const seq = ++readSequence
  const request = getDataPool(poolId, { limit: LINKED_PREVIEW_ROWS, runColumns: true })
    .then(response => {
      const read = { response, seq }
      // Keep the read that started last: an older one may finish after it.
      const kept = store.get(poolId)
      if (!kept || kept.read.seq < seq) store.set(poolId, { read, at: Date.now() })
      readListeners.forEach(listener => listener(getDataPool, poolId, read))
      return read
    }, (error: unknown) => {
      if (typeof error === 'object' && error !== null) failedSeqs.set(error, seq)
      throw error
    })
    .finally(() => {
      if (pendingReads.get(poolId)?.request === request) pendingReads.delete(poolId)
    })
  reads.set(poolId, { seq, request })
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
    if (id) reloads.set(id, ++readSequence)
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
    readLinkedDataPoolPreview(getDataPool, id, linkedReadAfter(id, refreshKey))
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

// The replay preflight's reads of a script's linked data pools live here, in
// the chunk the linked dataset view and reference scope already share, so the
// script editor's own chunk does not carry them.

function replayReadNotVisible(error: unknown): boolean {
  const status = typeof error === 'object' && error !== null ? (error as { status?: unknown }).status : undefined
  return status === 404 || status === 403
}

/**
 * The replay's view of a data pool read: its name, whether it is archived and
 * how many rows a run reads. The count comes from the controller's run
 * columns, and only a scan that read every stored row gives one: the scan
 * reads rows of every status up to its limit, while a replay skips inactive
 * rows as it reads, so a partial scan that found no active row may still
 * leave active rows past it for the replay.
 */
export function linkedReplayPoolOf(response: PreviewResponse, projectId: string | undefined): LinkedReplayPool | null {
  const read = linkedPoolRead(response, projectId)
  if (!read) return null
  const facts = response.run_columns
  let activeRows: number | null = null
  if (facts?.complete) activeRows = facts.active_rows
  return { name: read.pool.name, archived: Boolean(read.pool.archived_at), activeRows }
}

/** The replay reads of some linked data pools, and the refresh key they were read for. */
interface LinkedReplayPoolReads {
  pools: LinkedReplayPools | undefined
  /** The refresh key the reads shown answered; 0 while none is shown. */
  readFor: number
}

function useLinkedReplayPoolReads(projectId: string | undefined, poolIds: readonly string[], refreshKey: number): LinkedReplayPoolReads {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const idsKey = poolIds.join('\n')
  const [state, setState] = useState<{ key: string; pools: LinkedReplayPools; readFor: number } | null>(null)
  const scope = `${normalizedProject(projectId)}\n${idsKey}`

  useEffect(() => {
    const ids = idsKey ? idsKey.split('\n') : []
    if (ids.length === 0) return undefined
    let cancelled = false
    void Promise.all(ids.map(async (id): Promise<[string, LinkedReplayPool | null | undefined]> => {
      try {
        const { response } = await readLinkedDataPoolPreview(getDataPool, id, linkedReadAfter(id, refreshKey))
        return [id, linkedReplayPoolOf(response, projectId)]
      } catch (error) {
        return [id, replayReadNotVisible(error) ? null : undefined]
      }
    })).then(entries => {
      if (cancelled) return
      const pools = new Map<string, LinkedReplayPool | null>()
      for (const [id, pool] of entries) if (pool !== undefined) pools.set(id, pool)
      setState({ key: scope, pools, readFor: refreshKey })
    })
    return () => {
      cancelled = true
    }
  }, [getDataPool, idsKey, projectId, refreshKey, scope])

  // A read for other links or another project is never shown.
  return idsKey && state?.key === scope ? { pools: state.pools, readFor: state.readFor } : { pools: undefined, readFor: 0 }
}

/**
 * Reads each data pool the script's links name, for the replay preflight,
 * through the same shared read the linked dataset view and the editor's
 * reference scope use (the data pool, its first rows and its run columns).
 * A data pool that is gone, in another project or not visible reads as null;
 * one whose read failed is left out, so the controller judges it. A new
 * refreshKey (nextLinkedDataPoolRefresh) reads them again, so a restored or
 * refilled data pool is not refused from an old read; the last reads stay
 * shown until it lands. Undefined until the reads finish.
 */
export function useLinkedReplayDataPools(projectId: string | undefined, poolIds: readonly string[], refreshKey = 0): LinkedReplayPools | undefined {
  return useLinkedReplayPoolReads(projectId, poolIds, refreshKey).pools
}

/** Which stored preflight the editor shows: a validation's (or a start's answer), or the run session's. */
export type StoredReplayPreflight = 'validation' | 'session'

/**
 * The script editor's replay reads of its draft's linked data pools: read
 * again when Checks & readiness opens, whenever refresh is called (a
 * Recheck), and whenever editorRefresh changes (Test data closed), so the
 * replay preflight never refuses from an old read.
 *
 * withChecks adds the editor's linked data pool checks to the preflight
 * shown. A stored preflight (the validation's object, or the run session's
 * id) keeps the controller's verdict on a linked dataset only until the
 * editor reads the data pools again after it answered: from then on the
 * editor's newer read of a data pool stands in its place, until the next
 * Recheck. The controller still decides when a replay starts.
 */
export function useScriptReplayDataPools(
  script: Pick<ScriptDefinition, 'data_sources' | 'project_id'>,
  projectId: string | undefined,
  readinessOpen: boolean,
  editorRefresh = 0,
  validation: ReplayPreflight | null = null,
  sessionId = '',
): { pools: LinkedReplayPools | undefined; refresh: () => void; withChecks: (preflight: ReplayPreflight, stored?: StoredReplayPreflight | null) => ReplayPreflight } {
  const [ownRefresh, setOwnRefresh] = useState(0)
  const refresh = useCallback(() => setOwnRefresh(nextLinkedDataPoolRefresh()), [])
  useEffect(() => { if (readinessOpen) refresh() }, [readinessOpen, refresh])
  // Both sources of refresh are points in one sequence: the later one is the read wanted.
  const requested = Math.max(ownRefresh, editorRefresh)
  // The refresh that had been asked for when each stored preflight answered.
  const [answered, setAnswered] = useState({ validation, validationAt: requested, sessionId, sessionAt: requested })
  if (answered.validation !== validation || answered.sessionId !== sessionId) {
    setAnswered({
      validation,
      validationAt: answered.validation === validation ? answered.validationAt : requested,
      sessionId,
      sessionAt: answered.sessionId === sessionId ? answered.sessionAt : requested,
    })
  }
  const sources = script.data_sources
  const ids = useMemo(() => linkedReplayPoolIds({ data_sources: sources }), [sources])
  const { pools, readFor } = useLinkedReplayPoolReads(script.project_id || projectId, ids, requested)
  const { validationAt, sessionAt } = answered
  const withChecks = useCallback((preflight: ReplayPreflight, stored?: StoredReplayPreflight | null) => {
    const reads = linkedReplayReads({ data_sources: sources }, pools)
    const answeredAt = stored === 'session' ? sessionAt : stored === 'validation' ? validationAt : null
    return withLinkedDataPoolChecks(answeredAt !== null && readFor > answeredAt ? withoutRereadLinkedDataPoolChecks(preflight, reads) : preflight, reads)
  }, [pools, readFor, sessionAt, sources, validationAt])
  return { pools, refresh, withChecks }
}
