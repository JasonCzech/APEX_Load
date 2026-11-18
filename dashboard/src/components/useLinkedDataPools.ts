import { useEffect, useMemo, useRef, useState } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { SharedDataPool } from '../types'
import type { ScriptDataSource } from '../types/scripts'
import { isLinkedDataset, linkedSourceColumns, type RunColumnFacts } from './linkedDatasetModel'
import type { LinkedColumns } from './referenceScopeModel'
import { linkedPoolRead, linkedReadErrorSeq, linkedReadAfter, normalizedProject, onLinkedDataPoolRead, onLinkedDataPoolReload, readLinkedDataPoolPreview, type LinkedDataPoolRead } from './useLinkedDataPool'

interface PoolRead {
  pool: SharedDataPool
  facts: RunColumnFacts
  /** The read's seq: an older read never replaces a newer one. */
  seq: number
}

type Reads = { project: string; byId: Record<string, PoolRead | { failed: true; seq: number }> }

/**
 * What each linked dataset of a script reads from its data pool now, keyed
 * by the dataset's lower-cased name: the columns a run reads and the data
 * pool's current name, for autocomplete, checks and pickers. A link whose
 * data pool is still loading, cannot be read, or is not in this project is
 * left out, so its saved column list stands. refreshKey (a point in the
 * read sequence, from nextLinkedDataPoolRefresh) reads every linked data
 * pool again, as it does in the linked dataset view, so the two share a
 * request; a later read in the view (Try again) updates this too.
 */
export function useLinkedDataPools(projectId: string | null | undefined, sources: ScriptDataSource[] | undefined, refreshKey = 0): LinkedColumns {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const project = projectId ? normalizedProject(projectId) : ''
  const idsKey = useMemo(() => [...new Set((sources || [])
    .filter(source => isLinkedDataset(source))
    .map(source => (source.pool_id || '').trim())
    .filter(Boolean))].sort().join('\n'), [sources])
  const [reads, setReads] = useState<Reads>({ project: '', byId: {} })
  // The highest read seq applied per data pool, checked before any update.
  const applied = useRef<{ project: string; seqs: Map<string, number> }>({ project: '', seqs: new Map() })
  // The data pools already read under this project, refresh key and client: adding a link reads only its own.
  const started = useRef<{ key: string; reader: unknown; ids: Set<string> }>({ key: '', reader: null, ids: new Set() })

  useEffect(() => {
    if (!project || !idsKey) return undefined
    let cancelled = false
    const ids = new Set(idsKey.split('\n'))
    if (applied.current.project !== project) applied.current = { project, seqs: new Map() }
    const seqs = applied.current.seqs
    // One update per read: a read already applied, or older than one applied, changes nothing.
    const settle = (id: string, seq: number, read: LinkedDataPoolRead | null) => {
      if ((seqs.get(id) ?? -1) >= seq) return
      seqs.set(id, seq)
      const answer = read && linkedPoolRead(read.response, project)
      setReads(previous => ({
        project,
        byId: { ...(previous.project === project ? previous.byId : {}), [id]: answer ? { pool: answer.pool, facts: answer.facts, seq } : { failed: true, seq } },
      }))
    }
    const stop = onLinkedDataPoolRead((reader, id, read) => {
      if (!cancelled && reader === getDataPool && ids.has(id)) settle(id, read.seq, read)
    })
    // This editor changed a data pool (added a column): read it again, after the reload.
    const stopReload = onLinkedDataPoolReload(id => {
      if (cancelled || !ids.has(id)) return
      readLinkedDataPoolPreview(getDataPool, id, linkedReadAfter(id, refreshKey))
        .then(read => { if (!cancelled) settle(id, read.seq, read) })
        .catch(error => { if (!cancelled) settle(id, linkedReadErrorSeq(error) ?? 0, null) })
    })
    const startedKey = `${project}\n${refreshKey}`
    if (started.current.key !== startedKey || started.current.reader !== getDataPool) started.current = { key: startedKey, reader: getDataPool, ids: new Set() }
    for (const id of ids) {
      if (started.current.ids.has(id)) continue
      started.current.ids.add(id)
      readLinkedDataPoolPreview(getDataPool, id, linkedReadAfter(id, refreshKey))
        // The listener applies a success; this only covers a read that settled before it listened.
        .then(read => { if (!cancelled) settle(id, read.seq, read) })
        // Unreadable now: the saved column list stands again.
        .catch(error => { if (!cancelled) settle(id, linkedReadErrorSeq(error) ?? 0, null) })
    }
    return () => {
      cancelled = true
      stop()
      stopReload()
    }
  }, [getDataPool, idsKey, project, refreshKey])

  return useMemo(() => {
    const linked: LinkedColumns = {}
    if (reads.project !== project) return linked
    for (const source of sources || []) {
      if (!isLinkedDataset(source) || !source.name) continue
      const read = reads.byId[(source.pool_id || '').trim()]
      if (read && 'pool' in read) {
        linked[source.name.trim().toLowerCase()] = {
          columns: linkedSourceColumns(source, read),
          poolName: read.pool.name,
          emptyColumns: read.facts.empty_columns,
          complete: read.facts.complete,
        }
      }
    }
    return linked
  }, [project, reads, sources])
}
