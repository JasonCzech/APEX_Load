import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { useProjectApi } from '../hooks/api/useProjectApi'
import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { ScriptDataSource } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import {
  discardedChangeMessage,
  emptyLedger,
  forgetOrphanedPool,
  forgetPool,
  holdAdoptedPools,
  ledgerAfterSave,
  ledgerFor,
  ledgerLeaveNote,
  linkNotSaved,
  noteOrphanedPool,
  poolSessionGeneration,
  recordAddedColumn,
  recordCreatedPool,
  releaseOrphanedPools,
  scriptLinksPool,
  takeOrphanedPools,
  withPools,
  type LedgerColumn,
  type LedgerPool,
  type SessionLedger,
} from './scriptPoolSessionLedger'
import { invalidateDataPools } from './useDataPools'

/** A data pool this edit created that the script no longer links, and whether deleting it is offered. */
export interface PoolDeleteOffer {
  pool: LedgerPool
  /**
   * checking: the conditions are being read; ready: Delete data pool is
   * offered; deleting: it is being deleted; kept: it is not offered (problem
   * says why); failed: the conditions could not be read (retry).
   */
  state: 'checking' | 'ready' | 'deleting' | 'kept' | 'failed'
  problem: string
  /**
   * unlinked: this edit linked it, then stopped (an undo); never-linked: this
   * edit made it but never linked it (a recovered or left-behind data pool);
   * handed: an earlier script edit made it.
   */
  origin: 'unlinked' | 'never-linked' | 'handed'
}

export interface ScriptPoolSessionLedger {
  /** Records a data pool this edit created and filled. */
  recordCreatedPool: (pool: LedgerPool) => void
  /** Records a column this edit added to a data pool. */
  recordAddedColumn: (column: LedgerColumn) => void
  /** Forgets a data pool deleted elsewhere (by the dialog that made it). */
  forgetPool: (poolId: string) => void
  /** The leave prompt's note, or '' when this edit changed no shared data. */
  leaveNote: string
  /** Data pools this edit created stand unlinked: leaving asks first even when the script is clean. */
  holdsUnlinkedPools: boolean
  /** Whether a link is not in the saved script yet. */
  linkNotSaved: (source: ScriptDataSource) => boolean
  /** Data pools this edit created that the script no longer links (after an undo or a discard). */
  offers: PoolDeleteOffer[]
  /** Deletes an offered data pool after the author confirms, checking again first. */
  deletePool: (poolId: string) => Promise<void>
  /** Keeps an offered data pool: it is not offered again. */
  keepPool: (poolId: string) => void
  /** Reads an offer's conditions again after they could not be read. */
  recheckPool: (poolId: string) => void
}

type Answer = { state: PoolDeleteOffer['state']; problem: string }


/**
 * The ledger for scope, carrying the edit of a new script over to the id its
 * first save gave it: the same edit, now under its id.
 */
function carriedLedger(previous: SessionLedger, project: string, scope: string): SessionLedger {
  if (previous.scope !== scope && previous.scope === `${project}:` && scope.startsWith(`${project}:`)) return { ...previous, scope }
  return ledgerFor(previous, scope)
}

/**
 * The shared data this unsaved script edit changed (scriptPoolSessionLedger).
 * A save drops what the saved script links; another script starts empty
 * (except the first save of a new script, which keeps its ledger). Data pools
 * handed over by an earlier editor of the project are offered here too, but
 * do not hold the leave prompt: only this edit's own changes do.
 */
export function useScriptPoolSessionLedger({
  projectId,
  scope,
  sources,
  savedSources,
  readSavedSources,
  savedKey,
  onError,
  onNotice,
}: {
  projectId: string | null | undefined
  /** The script being edited: its id, or '' for a new one. */
  scope: string
  sources: ScriptDataSource[] | undefined
  /** The datasets of the script as last saved, as rendered. */
  savedSources: ScriptDataSource[] | undefined
  /** The datasets of the script as last saved, read now (a save may not have rendered yet). */
  readSavedSources?: () => ScriptDataSource[] | undefined
  /** Changes when the saved document changes (a save, or the editor taking another baseline). */
  savedKey: string
  onError?: (message: string) => void
  onNotice?: (message: string) => void
}): ScriptPoolSessionLedger {
  const api = useMaybeApi()
  const scriptApi = useScriptApi()
  const projectApi = useProjectApi()
  const getDataPool = api?.getDataPool ?? scriptApi.getDataPool
  const deleteDataPool = api?.deleteDataPool ?? scriptApi.deleteDataPool
  const getSharedAssetUsage = api?.getSharedAssetUsage ?? projectApi.getSharedAssetUsage
  const project = projectId || ''
  const fullScope = `${project}:${scope}`
  const [held, setHeld] = useState<SessionLedger>(() => emptyLedger(fullScope))
  const ledger = ledgerFor(held, fullScope)
  // Handed over by an earlier editor of the project; not part of this edit, but offered here.
  const [adopted, setAdopted] = useState<{ projectId: string; pools: LedgerPool[] }>({ projectId: '', pools: [] })
  const adoptedPools = useMemo(() => (adopted.projectId === project ? adopted.pools : []), [adopted, project])
  const callbacks = useRef({ onError, onNotice })
  callbacks.current = { onError, onNotice }
  const sourcesRef = useRef(sources)
  sourcesRef.current = sources
  const savedSourcesRef = useRef(savedSources)
  savedSourcesRef.current = savedSources
  const readSavedRef = useRef(readSavedSources)
  readSavedRef.current = readSavedSources
  /** What is saved right now: a save that has not rendered yet counts. */
  const savedNow = () => readSavedRef.current?.() ?? savedSourcesRef.current
  // Data pools this edit linked at some point: an undo then unlinks them; others were never linked.
  const everLinked = useRef(new Set<string>())
  for (const source of sources || []) if (source.pool_id) everLinked.current.add(source.pool_id.trim())

  // The saved document changed: only what the saved script links is no longer pending.
  const savedRef = useRef(savedKey)
  useEffect(() => {
    if (savedRef.current === savedKey) return
    savedRef.current = savedKey
    // One updater carries a new script's edit to its id and drops what the save keeps, in either order.
    setHeld(previous => ledgerAfterSave(carriedLedger(previous, project, fullScope), savedSourcesRef.current))
  }, [fullScope, project, savedKey])

  const record = useCallback((change: (current: SessionLedger) => SessionLedger) => {
    setHeld(previous => change(ledgerFor(previous, fullScope)))
  }, [fullScope])

  // The owner generation this editor opened under: after a change of user it neither takes nor hands on.
  const [generation] = useState(poolSessionGeneration)
  // Data pools an earlier editor of this project handed over: say so here, and offer them.
  useEffect(() => {
    if (!project) return
    const taken = takeOrphanedPools(project, generation)
    if (taken.length === 0) return
    setAdopted(previous => ({ projectId: project, pools: withPools(previous.projectId === project ? previous.pools : [], taken.map(entry => entry.pool)) }))
    for (const { message } of taken) callbacks.current.onNotice?.(message)
  }, [generation, project])

  // The editor moved: the first save of a new script keeps its ledger; another script hands this one's over.
  const latest = useRef({ project, fullScope, held, adopted: adoptedPools })
  latest.current = { project, fullScope, held, adopted: adoptedPools }
  const pendingOf = (pools: LedgerPool[]) => pools.filter(pool => !scriptLinksPool(savedNow(), pool.poolId))
  const previousScope = useRef(fullScope)
  useEffect(() => {
    const before = previousScope.current
    previousScope.current = fullScope
    if (before === fullScope) return
    const beforeProject = before.slice(0, before.indexOf(':'))
    const lastLedger = held.scope === before ? held : emptyLedger(before)
    // A new script saved for the first time: the same edit, now under its id (a save in the same commit filters it too).
    if (beforeProject === project && before === `${project}:`) {
      setHeld(previous => carriedLedger(previous, project, fullScope))
      return
    }
    const left = pendingOf(lastLedger.pools)
    if (beforeProject === project) {
      // The same editor now shows another script of the project: what the last one left stays offered here.
      if (left.length > 0) setAdopted(previous => ({ projectId: project, pools: withPools(previous.projectId === project ? previous.pools : [], left) }))
      return
    }
    // Another project: everything this editor held goes back to that project's next editor, and is not held here any more.
    releaseOrphanedPools(learned)
    for (const pool of withPools(left, adopted.projectId === beforeProject ? adopted.pools : [])) noteOrphanedPool(beforeProject, pool, discardedChangeMessage(pool.name), generation)
    setAdopted(previous => (previous.projectId === beforeProject ? { projectId: '', pools: [] } : previous))
    setHeld(previous => (previous.scope === before ? emptyLedger(fullScope) : previous))
  }, [fullScope]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => () => {
    const { project: last, fullScope: lastScope, held: lastHeld, adopted: handed } = latest.current
    releaseOrphanedPools(learned)
    if (!last) return
    const own = lastHeld.scope === lastScope ? lastHeld.pools : []
    for (const pool of pendingOf(withPools(own, handed))) noteOrphanedPool(last, pool, discardedChangeMessage(pool.name), generation)
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const unlinked = useMemo(() => {
    return withPools(ledger.pools, adoptedPools).filter(pool => !scriptLinksPool(sources, pool.poolId))
  }, [adoptedPools, ledger.pools, sources])
  const unlinkedKey = unlinked.map(pool => pool.poolId).join('\n')
  const ownUnlinked = unlinked.filter(pool => ledger.pools.some(entry => entry.poolId === pool.poolId))
  const [answers, setAnswers] = useState<Record<string, Answer>>({})
  const [attempt, setAttempt] = useState(0)
  const deleting = useRef(new Set<string>())

  const check = useCallback(async (entry: LedgerPool): Promise<Answer & { resolved?: LedgerPool }> => {
    if (!projectId) return { state: 'kept', problem: 'There is no project.' }
    try {
      const { checkDeleteOffer } = await import('./poolSessionDeleteCheck')
      return await checkDeleteOffer(entry, projectId, getDataPool, getSharedAssetUsage)
    } catch (error) {
      // The check itself could not load or run: say so, and let it be retried.
      return { state: 'failed', problem: `Whether it can be deleted could not be checked: ${getErrorMessage(error, 'try again')}` }
    }
  }, [getDataPool, getSharedAssetUsage, projectId])

  // Each data pool the script stopped linking is checked while it stays unlinked; a failed check can be retried.
  useEffect(() => {
    let cancelled = false
    for (const entry of unlinked) {
      if (answers[entry.poolId] && answers[entry.poolId].state !== 'checking') continue
      void check(entry).then(({ resolved, ...answer }) => {
        if (cancelled) return
        // Read back by its id: from now on its baseline is the data pool as created.
        if (resolved) {
          const swap = (pools: LedgerPool[]) => pools.map(pool => (pool.poolId === resolved.poolId ? resolved : pool))
          setAdopted(previous => ({ ...previous, pools: swap(previous.pools) }))
          setHeld(previous => ({ ...previous, pools: swap(previous.pools) }))
        }
        setAnswers(previous => ({ ...previous, [entry.poolId]: answer }))
        // A handed-over data pool that can never be offered (gone, in use, unverifiable) is let go.
        if (answer.state === 'kept' && adoptedPools.some(pool => pool.poolId === entry.poolId) && !ledger.pools.some(pool => pool.poolId === entry.poolId)) {
          setAdopted(previous => ({ ...previous, pools: previous.pools.filter(pool => pool.poolId !== entry.poolId) }))
        }
      })
    }
    return () => { cancelled = true }
  }, [unlinkedKey, attempt]) // eslint-disable-line react-hooks/exhaustive-deps
  // Linked again (redo): its check no longer stands.
  useEffect(() => {
    setAnswers(previous => {
      const keep = Object.fromEntries(Object.entries(previous).filter(([poolId]) => unlinked.some(pool => pool.poolId === poolId)))
      return Object.keys(keep).length === Object.keys(previous).length ? previous : keep
    })
  }, [unlinkedKey]) // eslint-disable-line react-hooks/exhaustive-deps

  // A data pool deleted here that the script links again (a redo): say so, once.
  const [deleted, setDeleted] = useState<Array<{ poolId: string; name: string }>>([])
  const warned = useRef(new Set<string>())
  useEffect(() => {
    for (const pool of deleted) {
      const linked = (sources || []).find(source => scriptLinksPool([source], pool.poolId))
      if (linked && !warned.current.has(pool.poolId)) {
        warned.current.add(pool.poolId)
        callbacks.current.onError?.(`The data pool ${pool.name} was deleted, but ${linked.name} links it again (a redo). Undo, or choose another data pool for ${linked.name}.`)
      }
      if (!linked) warned.current.delete(pool.poolId)
    }
  }, [deleted, sources])

  const offers = useMemo<PoolDeleteOffer[]>(() => unlinked.map(pool => {
    const answer = answers[pool.poolId]
    const own = ledger.pools.some(entry => entry.poolId === pool.poolId)
    const origin: PoolDeleteOffer['origin'] = !own ? 'handed' : everLinked.current.has(pool.poolId) ? 'unlinked' : 'never-linked'
    return { pool, state: answer ? answer.state : 'checking', problem: answer?.problem || '', origin }
  }), [answers, ledger.pools, unlinked])

  const forget = useCallback((poolId: string) => {
    record(current => forgetPool(current, poolId))
    setAdopted(previous => ({ ...previous, pools: previous.pools.filter(pool => pool.poolId !== poolId) }))
  }, [record])

  const setAnswer = (poolId: string, answer: Answer) => setAnswers(previous => ({ ...previous, [poolId]: answer }))

  const deletePool = useCallback(async (poolId: string) => {
    const own = ledger.pools.find(pool => pool.poolId === poolId)
    const entry = own || adoptedPools.find(pool => pool.poolId === poolId)
    if (!entry || !projectId || deleting.current.has(poolId)) return
    deleting.current.add(poolId)
    setAnswer(poolId, { state: 'deleting', problem: '' })
    const stop = (answer: Answer, message?: string) => {
      setAnswer(poolId, answer)
      if (message) callbacks.current.onError?.(message)
    }
    try {
      const { confirmAndDeletePool } = await import('./poolSessionDeleteCheck')
      const result = await confirmAndDeletePool(entry, own ? 'own' : 'handed', projectId, {
        linkedNow: () => scriptLinksPool(sourcesRef.current, poolId),
        getDataPool,
        getSharedAssetUsage,
        deleteDataPool,
      })
      if (result.outcome === 'cancelled') {
        stop({ state: 'ready', problem: '' })
        return
      }
      if (result.outcome !== 'deleted') {
        stop({ state: result.outcome, problem: result.problem }, result.message)
        return
      }
      invalidateDataPools(projectId)
      forget(poolId)
      forgetOrphanedPool(projectId, poolId)
      setDeleted(previous => [...previous, { poolId, name: entry.name }])
      callbacks.current.onNotice?.(`Deleted the data pool ${entry.name}.`)
    } catch (error) {
      // Anything unexpected (the confirm, a check that could not load): the offer can be tried again.
      stop({ state: 'failed', problem: `It could not be deleted: ${getErrorMessage(error, 'try again')}` })
    } finally {
      deleting.current.delete(poolId)
    }
  }, [adoptedPools, deleteDataPool, forget, getDataPool, getSharedAssetUsage, ledger.pools, projectId])

  const recheckPool = useCallback((poolId: string) => {
    setAnswers(previous => ({ ...previous, [poolId]: { state: 'checking', problem: '' } }))
    setAttempt(value => value + 1)
  }, [])
  // What a closed dialog learns later about a data pool handed over here replaces that entry, checked again.
  const learned = useCallback((pool: LedgerPool) => {
    setAdopted(previous => ({ ...previous, pools: previous.pools.map(entry => (entry.poolId === pool.poolId ? pool : entry)) }))
    recheckPool(pool.poolId)
  }, [recheckPool])
  // What it holds as handed over, held for that (again on every change, idempotent).
  useEffect(() => holdAdoptedPools(learned, project, adoptedPools.map(pool => pool.poolId), generation), [adoptedPools, generation, learned, project])

  const recordCreated = useCallback((pool: LedgerPool) => record(current => recordCreatedPool(current, pool)), [record])
  const recordColumn = useCallback((column: LedgerColumn) => record(current => recordAddedColumn(current, column)), [record])
  const notSaved = useCallback((source: ScriptDataSource) => linkNotSaved(source, savedSources), [savedSources])
  const ownNames = ownUnlinked.map(pool => pool.name)
  const baseNote = ledgerLeaveNote(ledger)
  const leaveNote = [
    baseNote,
    ownNames.length > 0 && !baseNote ? `The data pool${ownNames.length === 1 ? '' : 's'} ${ownNames.join(', ')} you created ${ownNames.length === 1 ? 'is' : 'are'} not used by this script and ${ownNames.length === 1 ? 'stays' : 'stay'} in Test data.` : '',
    ledger.pools.length > 0 ? 'If you leave, you are offered to delete what nothing uses the next time you open a script in this project, until this page reloads.' : '',
  ].filter(Boolean).join(' ')

  return useMemo(() => ({
    recordCreatedPool: recordCreated,
    recordAddedColumn: recordColumn,
    forgetPool: forget,
    leaveNote,
    holdsUnlinkedPools: ownUnlinked.length > 0,
    linkNotSaved: notSaved,
    offers,
    deletePool,
    keepPool: forget,
    recheckPool,
  }), [deletePool, forget, leaveNote, notSaved, offers, ownUnlinked.length, recheckPool, recordColumn, recordCreated])
}
