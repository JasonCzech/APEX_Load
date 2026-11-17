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
import { sampleDataPoolColumns } from './dataPoolColumnSample'
import { STRATEGY_OPTION_LABELS } from './scriptEditorParameterDataModel'
import { useDataPools } from './useDataPools'
import { useEditorDialogRef } from './useEditorDialogRef'
import DialogLayer from './ux/DialogLayer'
import './LinkDataPoolDialog.css'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'

/**
 * What the link is for: a new dataset (for a parameter, which then reads it);
 * a name the script reads but does not hold; a dataset whose own rows the
 * data pool replaces; or a link that moves to another data pool. `expected`
 * is the dataset the action started from. `then` runs with the new link once
 * it is in the script (a parameter draft picks it up, say).
 */
export type LinkDataPoolMode = (
  | { kind: 'add'; parameter?: { index: number; name: string } }
  | { kind: 'alias'; alias: string }
  | { kind: 'replace'; index: number; expected: ScriptDataSource; name: string; rows: number; strategy?: string; preselectPoolId?: string }
  | { kind: 'change'; index: number; expected: ScriptDataSource; name: string; poolId: string; strategy?: string }
) & { then?: (source: ScriptDataSource) => void }

/** The dataset name a mode links under, or '' when the author names it. */
function fixedName(mode: LinkDataPoolMode): string {
  if (mode.kind === 'alias') return mode.alias
  if (mode.kind === 'replace' || mode.kind === 'change') return mode.name
  return ''
}

const STRATEGIES = ['sequential', 'random', 'unique', 'pop']

export default function LinkDataPoolDialog({
  projectId,
  script,
  mode,
  onLink,
  onClose,
  onCreateDataPool,
  onExportRows,
}: {
  projectId: string
  script: ScriptDefinition
  mode: LinkDataPoolMode
  /** Called with the new link; the editor adds it to the script. */
  onLink: (source: ScriptDataSource) => void
  onClose: () => void
  /** Opens Test data to create a data pool, for viewers who may. */
  onCreateDataPool?: () => void
  /** Replace mode: downloads the rows the script holds now, before they are removed. */
  onExportRows?: () => void
}) {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const titleId = useId()
  const pools = useDataPools(projectId)
  const [search, setSearch] = useState('')
  const [selectedId, setSelectedId] = useState(mode.kind === 'replace' ? mode.preselectPoolId || '' : '')
  const [name, setName] = useState(fixedName(mode))
  const [nameTouched, setNameTouched] = useState(false)
  const [strategy, setStrategy] = useState((mode.kind === 'replace' || mode.kind === 'change') && mode.strategy ? mode.strategy : 'sequential')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const mountedRef = useRef(true)
  useEffect(() => () => { mountedRef.current = false }, [])

  const safeClose = () => { if (!busy) onClose() }
  const dialogRef = useEditorDialogRef(safeClose)

  const read = useMemo(() => (fixedName(mode) ? datasetReadColumns(script, fixedName(mode)) : []), [mode, script])
  const currentPoolId = mode.kind === 'change' ? mode.poolId : ''
  const shown = useMemo(() => {
    const query = search.trim().toLowerCase()
    return pools.activePools.filter(pool => pool.id !== currentPoolId && (!query || pool.name.toLowerCase().includes(query)))
  }, [currentPoolId, pools.activePools, search])
  const selected = pools.activePools.find(pool => pool.id === selectedId && pool.id !== currentPoolId) || null
  const nameProblem = mode.kind === 'add' ? linkNameProblem(script, name) : ''
  // A replaced or moved dataset keeps its name, so every step and parameter
  // that reads it reads the data pool; a column it lacks would break them.
  const keepsName = mode.kind === 'replace' || mode.kind === 'change'
  const shortOf = (columns: string[]) => {
    const compatibility = linkCompatibility(read, columns)
    return compatibility.missing.length + compatibility.caseOnly.length
  }
  // The declared column list can lag the rows, so a short list is confirmed against rows on submit.
  const selectedColumns = selected ? dataPoolColumns(selected) : []
  const listedShort = keepsName && selected && selectedColumns.length > 0 ? shortOf(selectedColumns) : 0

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
    let checkedRows = ''
    // A parameter (saved or draft) picks its column from the link's columns.
    const forParameter = mode.kind === 'add' && Boolean(mode.parameter || mode.then)
    if (columns.length === 0 || forParameter || (keepsName && shortOf(columns) > 0)) {
      // The declared column list can lag the rows: learn the columns runs read from the active rows too.
      try {
        const wanted = keepsName ? read : mode.kind === 'add' && mode.parameter ? [mode.parameter.name] : []
        const sample = await sampleDataPoolColumns(getDataPool, selected.id, wanted)
        columns = sample.columns
        if (!sample.complete) checkedRows = ` (checked its first ${sample.rowsRead.toLocaleString()} rows)`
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
    if (keepsName && read.length > 0) {
      // The list did not say which columns the data pool has; now its rows do.
      const compatibility = linkCompatibility(read, columns)
      const notes = [
        ...compatibility.missing.map(column => `${selected.name} has no column ${column}${checkedRows}, which this script reads.`),
        ...compatibility.caseOnly.map(([column, other]) => `The script reads ${column}; ${selected.name} spells it ${other}.`),
      ]
      if (notes.length > 0) {
        setError(`${notes.join(' ')} Choose another data pool, or add the column in Test data.`)
        return
      }
    }
    onLink(linkedDatasetFor(selected, name.trim(), columns, strategy))
  }

  const title = mode.kind === 'alias'
    ? `Link a data pool for ${mode.alias}`
    : mode.kind === 'add' && mode.parameter
      ? `Link a data pool for the parameter ${mode.parameter.name}`
    : mode.kind === 'replace'
      ? `Use a data pool for ${mode.name}`
      : mode.kind === 'change'
        ? `Change the data pool ${mode.name} links`
        : 'Link a data pool'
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
              {mode.kind === 'replace' && (
                <p role="status">
                  {mode.name} keeps its name, so the steps and parameters that read it read the data pool.{' '}
                  {(mode.expected.encoding || '').trim()
                    ? 'The rows stored in this script (encoded) are removed; Undo structural edit restores them.'
                    : mode.rows > 0
                    ? `The ${mode.rows.toLocaleString()} row${mode.rows === 1 ? '' : 's'} stored in this script are removed; Undo structural edit restores them.`
                    : 'Where it reads its rows from now is removed; Undo structural edit restores it.'}{' '}
                  {onExportRows && <button type="button" className="btn btn-sm btn-secondary" onClick={onExportRows}>Export rows</button>}
                </p>
              )}
              {pools.loading && pools.pools.length === 0 ? (
                <LoadingState what="data pools" inline />
              ) : pools.error && pools.pools.length === 0 ? (
                <p role="alert">
                  Could not load data pools.{' '}
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => void pools.refresh()}>Try again</button>
                </p>
              ) : mode.kind === 'change' && pools.activePools.length > 0 && pools.activePools.every(pool => pool.id === currentPoolId) ? (
                <EmptyState
                  compact
                  title="No other data pool to link."
                  hint={onCreateDataPool ? undefined : 'Ask a project editor to create one in Test data.'}
                  action={onCreateDataPool && <button type="button" className="btn btn-sm btn-secondary" onClick={onCreateDataPool}>Create a data pool</button>}
                />
              ) : pools.activePools.length === 0 ? (
                <EmptyState
                  compact
                  title={pools.pools.length > 0 ? 'Every data pool in this project is archived.' : 'No data pools yet.'}
                  hint={onCreateDataPool ? undefined : 'Ask a project editor to create one in Test data.'}
                  action={onCreateDataPool && <button type="button" className="btn btn-sm btn-secondary" onClick={onCreateDataPool}>Create a data pool</button>}
                />
              ) : (
                <>
                  <label>Find a data pool<input type="search" autoComplete="off" value={search} disabled={busy} onChange={event => setSearch(event.target.value)} /></label>
                  <div className="link-data-pool-list" role="radiogroup" aria-label="Data pools">
                    {shown.length === 0 && <p role="status">No data pool matches.</p>}
                    {shown.map(pool => {
                      const columns = dataPoolColumns(pool)
                      const verdict = compatibilityLabel(read, columns.length ? linkCompatibility(read, columns) : null)
                      const facts = [rowsLabel(pool), columns.length ? `${columns.length} column${columns.length === 1 ? '' : 's'}` : ''].filter(Boolean).join(' · ')
                      return (
                        <label key={pool.id} className={`link-data-pool-option${pool.id === selectedId ? ' is-selected' : ''}`}>
                          <input type="radio" name={`${titleId}-pool`} checked={pool.id === selectedId} disabled={busy} onChange={() => choose(pool)} />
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
                  ? <ul className="new-test-inline-note" role="status">
                    {notes.map(note => <li key={note}>{note}</li>)}
                    {listedShort > 0 && <li>Its rows are checked for these columns when you continue.</li>}
                  </ul>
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
              <button type="submit" className="btn btn-primary" disabled={busy || !selected || Boolean(nameProblem)}>
                {busy ? 'Linking…' : mode.kind === 'replace' ? 'Use this data pool' : mode.kind === 'change' ? 'Change data pool' : 'Link data pool'}
              </button>
              <button type="button" className="btn btn-ghost" disabled={busy} onClick={safeClose}>Cancel</button>
            </div>
          </form>
        </div>
      </div>
    </DialogLayer>
  )
}
