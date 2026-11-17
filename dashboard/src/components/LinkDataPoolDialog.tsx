import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { SharedDataPool, SharedDataPoolListEntry } from '../types/dataPools'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { dialogBackdropProps } from './dialogBackdropProps'
import {
  compatibilityLabel,
  dataPoolColumns,
  datasetNameForPool,
  datasetReadColumns,
  linkCompatibility,
  linkedDatasetFor,
  linkNameProblem,
  linkRunReadColumns,
  readColumnStatuses,
  refusedReadColumns,
  runColumnFacts,
  type RunColumnFacts,
} from './linkedDatasetModel'
import { STRATEGY_OPTION_LABELS } from './scriptEditorParameterDataModel'
import { useDataPools } from './useDataPools'
import { linkedReadKey, readLinkedDataPoolPreview } from './useLinkedDataPool'
import { useEditorDialogRef } from './useEditorDialogRef'
import DialogLayer from './ux/DialogLayer'
import './LinkDataPoolDialog.css'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'

/** A new dataset, or a link for a name the script already reads. */
export type LinkDataPoolMode = { kind: 'add' } | { kind: 'alias'; alias: string }

const STRATEGIES = ['sequential', 'random', 'unique', 'pop']

export default function LinkDataPoolDialog({
  projectId,
  script,
  mode,
  onLink,
  onClose,
  onCreateDataPool,
  refreshKey = 0,
}: {
  projectId: string
  script: ScriptDefinition
  mode: LinkDataPoolMode
  /** Called with the new link; the editor adds it to the script. */
  onLink: (source: ScriptDataSource) => void
  onClose: () => void
  /** Opens Test data to create a data pool, for viewers who may. */
  onCreateDataPool?: () => void
  /** The editor's data pool refresh key: the dialog's read is the one the new link's views reuse. */
  refreshKey?: number
}) {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const titleId = useId()
  const pools = useDataPools(projectId)
  const [search, setSearch] = useState('')
  const [selectedId, setSelectedId] = useState('')
  const [name, setName] = useState(mode.kind === 'alias' ? mode.alias : '')
  const [nameTouched, setNameTouched] = useState(false)
  const [strategy, setStrategy] = useState('sequential')
  const [busy, setBusy] = useState(false)
  // What a run reads of the chosen data pool's columns, once read.
  const [chosen, setChosen] = useState<{ poolId: string; facts: RunColumnFacts } | null>(null)
  const [chosenError, setChosenError] = useState<{ poolId: string; message: string } | null>(null)
  const [retry, setRetry] = useState(0)
  const [error, setError] = useState('')
  const mountedRef = useRef(true)
  useEffect(() => () => { mountedRef.current = false }, [])

  const safeClose = () => { if (!busy) onClose() }
  const dialogRef = useEditorDialogRef(safeClose)

  const read = useMemo(() => (mode.kind === 'alias' ? datasetReadColumns(script, mode.alias) : []), [mode, script])
  const shown = useMemo(() => {
    const query = search.trim().toLowerCase()
    return pools.activePools.filter(pool => !query || pool.name.toLowerCase().includes(query))
  }, [pools.activePools, search])
  const selected = pools.activePools.find(pool => pool.id === selectedId) || null
  const runRead = useMemo(() => (mode.kind === 'alias' ? linkRunReadColumns(script, mode.alias) : []), [mode, script])
  const selectedFacts = chosen && chosen.poolId === selectedId ? chosen.facts : null

  // The chosen data pool's columns as a run reads them, through the reader the
  // linked dataset views share: the read is reused once the link is made.
  const readRunColumns = async (poolId: string): Promise<RunColumnFacts> => {
    const { response } = await readLinkedDataPoolPreview(getDataPool, poolId, linkedReadKey(poolId, refreshKey))
    const rows = response.rows || []
    return runColumnFacts(response.data_pool, rows, response.total ?? response.count ?? rows.length, response.run_columns)
  }
  useEffect(() => {
    if (!selectedId) return undefined
    let cancelled = false
    setChosenError(null)
    readRunColumns(selectedId)
      .then(facts => { if (!cancelled) setChosen({ poolId: selectedId, facts }) })
      .catch(cause => { if (!cancelled) setChosenError({ poolId: selectedId, message: getErrorMessage(cause, 'Could not read the data pool.') }) })
    return () => { cancelled = true }
  }, [selectedId, retry]) // eslint-disable-line react-hooks/exhaustive-deps
  const selectedError = chosenError && chosenError.poolId === selectedId ? chosenError.message : ''
  const nameProblem = mode.kind === 'add' ? linkNameProblem(script, name) : ''

  const choose = (pool: SharedDataPool) => {
    setSelectedId(pool.id)
    setError('')
    if (mode.kind === 'add' && !nameTouched) setName(datasetNameForPool(script, pool.name))
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (!selected || busy || nameProblem) return
    setBusy(true)
    setError('')
    // The columns a run reads: the declared ones and every active row's keys.
    let columns = selectedFacts?.columns
    if (!columns) {
      try {
        columns = (await readRunColumns(selected.id)).columns
      } catch (cause) {
        if (mountedRef.current) {
          setError(getErrorMessage(cause, 'Could not read the data pool.'))
          setBusy(false)
        }
        return
      }
    }
    if (!mountedRef.current) return
    setBusy(false)
    onLink(linkedDatasetFor(selected, name.trim(), columns, strategy))
  }

  const title = mode.kind === 'alias' ? `Link a data pool for ${mode.alias}` : 'Link a data pool'
  const rowsLabel = (pool: SharedDataPool) => {
    const count = (pool as SharedDataPoolListEntry).row_count
    return typeof count === 'number' ? `${count.toLocaleString()} stored row${count === 1 ? '' : 's'}` : ''
  }

  return (
    <DialogLayer>
      <div className="editor-dialog-backdrop" {...dialogBackdropProps(safeClose)}>
        <div ref={dialogRef} className="editor-dialog link-data-pool-dialog" role="dialog" aria-modal="true" aria-labelledby={titleId} aria-busy={busy}>
          <form onSubmit={event => void submit(event)}>
            <div className="editor-dialog-header">
              <h3 id={titleId} className="panel-title">{title}</h3>
              <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={safeClose}>Close</button>
            </div>
            <div className="editor-dialog-body">
              <p>
                A test copies the data pool&apos;s active rows when it is created, and a replay reads its first rows when it
                starts. A scenario can still supply different data under the same name.
              </p>
              {pools.loading && pools.pools.length === 0 ? (
                <LoadingState what="data pools" inline />
              ) : pools.error && pools.pools.length === 0 ? (
                <p role="alert">
                  Could not load data pools.{' '}
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => void pools.refresh()}>Try again</button>
                </p>
              ) : pools.activePools.length === 0 ? (
                <EmptyState
                  compact
                  title={pools.pools.length > 0 ? 'Every data pool in this project is archived.' : 'No data pools yet.'}
                  hint={onCreateDataPool ? undefined : 'Ask a project editor to create one in Test data.'}
                  action={onCreateDataPool && <button type="button" className="btn btn-sm btn-secondary" onClick={onCreateDataPool}>Create a data pool</button>}
                />
              ) : (
                <>
                  <label>Find a data pool<input type="search" autoComplete="off" value={search} onChange={event => setSearch(event.target.value)} /></label>
                  <div className="link-data-pool-list" role="radiogroup" aria-label="Data pools">
                    {shown.length === 0 && <p role="status">No data pool matches.</p>}
                    {shown.map(pool => {
                      const columns = dataPoolColumns(pool)
                      const verdict = compatibilityLabel(read, columns.length ? linkCompatibility(read, columns) : null)
                      const facts = [rowsLabel(pool), columns.length ? `${columns.length} column${columns.length === 1 ? '' : 's'}` : ''].filter(Boolean).join(' · ')
                      return (
                        <label key={pool.id} className={`link-data-pool-option${pool.id === selectedId ? ' is-selected' : ''}`}>
                          <input type="radio" name={`${titleId}-pool`} checked={pool.id === selectedId} onChange={() => choose(pool)} />
                          <span>
                            <strong>{pool.name}</strong>
                            {facts && <small> {facts}</small>}
                            {verdict && <small className="link-data-pool-verdict"> · {verdict}</small>}
                          </span>
                        </label>
                      )
                    })}
                  </div>
                </>
              )}
              {selected && selectedError && (
                <p role="alert">
                  Could not check the columns of {selected.name}: {selectedError.replace(/\.+$/, '')}.{' '}
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => setRetry(value => value + 1)}>Try again</button>
                </p>
              )}
              {selected && read.length > 0 && selectedFacts && (() => {
                // What a run would refuse, by the controller's rules over every row.
                const notes = refusedReadColumns(readColumnStatuses(runRead, selectedFacts), selectedFacts, runRead)
                return notes.length > 0
                  ? <ul className="new-test-inline-note" role="status">{notes.map(note => <li key={note}>{note}</li>)}</ul>
                  : null
              })()}
              {mode.kind === 'add' && (
                <label>
                  Dataset name
                  <input value={name} disabled={busy} onChange={event => { setName(event.target.value); setNameTouched(true) }} aria-invalid={Boolean(name && nameProblem)} aria-describedby={name && nameProblem ? `${titleId}-name-problem` : undefined} />
                  <small>Steps read it as <code>{`{{data.${name.trim() || '<name>'}.<column>}}`}</code>.</small>
                </label>
              )}
              {mode.kind === 'add' && name && nameProblem && <p id={`${titleId}-name-problem`} role="alert">{nameProblem}</p>}
              <label>
                Row strategy
                <select value={strategy} disabled={busy} onChange={event => setStrategy(event.target.value)}>
                  {STRATEGIES.map(option => <option key={option} value={option}>{STRATEGY_OPTION_LABELS[option] || option}</option>)}
                </select>
                <small>How steps take rows from the copy a test makes of the data pool&apos;s active rows. Rows are not used up across runs or scripts.</small>
              </label>
              {error && <p role="alert">{error}</p>}
            </div>
            <div className="editor-dialog-footer">
              <button type="submit" className="btn btn-primary" disabled={busy || !selected || Boolean(nameProblem)}>{busy ? 'Linking…' : 'Link data pool'}</button>
              <button type="button" className="btn btn-ghost" disabled={busy} onClick={safeClose}>Cancel</button>
            </div>
          </form>
        </div>
      </div>
    </DialogLayer>
  )
}
