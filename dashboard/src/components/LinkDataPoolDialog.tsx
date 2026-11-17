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
} from './linkedDatasetModel'
import { STRATEGY_OPTION_LABELS } from './scriptEditorParameterDataModel'
import { useDataPools } from './useDataPools'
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
}: {
  projectId: string
  script: ScriptDefinition
  mode: LinkDataPoolMode
  /** Called with the new link; the editor adds it to the script. */
  onLink: (source: ScriptDataSource) => void
  onClose: () => void
  /** Opens Test data to create a data pool, for viewers who may. */
  onCreateDataPool?: () => void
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
    let columns = dataPoolColumns(selected)
    if (columns.length === 0) {
      // A data pool with no column order: learn the columns from its rows.
      try {
        const detail = await getDataPool(selected.id, { limit: 50 })
        columns = dataPoolColumns(detail.data_pool, detail.rows || [])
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
              {selected && read.length > 0 && (() => {
                const compatibility = linkCompatibility(read, dataPoolColumns(selected))
                const notes = [
                  ...compatibility.missing.map(column => `This data pool has no column ${column}, which this script reads.`),
                  ...compatibility.caseOnly.map(([column, other]) => `The script reads ${column}; the data pool spells it ${other}.`),
                ]
                return notes.length > 0 && dataPoolColumns(selected).length > 0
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
