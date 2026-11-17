import { useMemo } from 'react'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import DatasetReadExplainer from './DatasetReadExplainer'
import {
  datasetReadColumns,
  linkCompatibility,
  linkedDatasetState,
  linkRefresh,
} from './linkedDatasetModel'
import type { DataAliasUsage } from './scriptDataUsageModel'
import { STRATEGY_OPTION_LABELS } from './scriptEditorParameterDataModel'
import { LINKED_PREVIEW_ROWS, useLinkedDataPool } from './useLinkedDataPool'
import DataRowGrid from './ux/DataRowGrid'
import './LinkDataPoolDialog.css'

const STRATEGIES = ['sequential', 'random', 'unique', 'pop']

/** What the editor offers a linked dataset. */
export interface DataPoolLinking {
  projectId: string
  /** Changes when a data pool may have changed (Test data was open); linked views read again. */
  refreshKey?: number
  /** Starts linking a data pool as a new dataset. */
  onLinkNew?: () => void
  /** Starts linking a data pool for a name the script reads but does not hold. */
  onLinkAlias?: (alias: string) => void
  /** Opens the data pool in Test data. */
  onOpenDataPool: (poolId: string) => void
  /** Saves new values into the link at index (strategy, columns, pool_name), with undo history. */
  onUpdateLink?: (index: number, patch: Partial<ScriptDataSource>) => void
}

export default function LinkedDatasetWorkspace({
  script,
  index,
  source,
  linking,
  readOnly = false,
  dataUsage,
  onRequestRemove,
  onShowParameter,
}: {
  script: ScriptDefinition
  index: number
  source: ScriptDataSource
  linking: DataPoolLinking | undefined
  readOnly?: boolean
  dataUsage?: DataAliasUsage[]
  onRequestRemove?: (name: string) => void
  onShowParameter: (index: number) => void
}) {
  const lookup = useLinkedDataPool(linking?.projectId, source.pool_id, linking?.refreshKey)
  const state = linkedDatasetState(source, lookup)
  const pool = state.kind === 'archived' || state.kind === 'empty' || state.kind === 'ready' ? state.pool : null
  const poolName = pool?.name || source.pool_name || 'the data pool'
  const read = useMemo(() => datasetReadColumns(script, source.name), [script, source.name])
  const usable = state.kind === 'ready' || state.kind === 'empty'
  // With no column known yet, a column check would only list every column read.
  const compatibility = pool && lookup.columns.length > 0 ? linkCompatibility(read, lookup.columns) : null
  const refresh = pool && usable ? linkRefresh(source, pool, lookup.columns) : null
  const stale = refresh && (refresh.added.length > 0 || refresh.removed.length > 0 || refresh.renamed)
  const strategy = (source.strategy || 'sequential').trim().toLowerCase() || 'sequential'
  const parameters = (script.parameters || []).filter(parameter => (parameter.data_source || '').trim().toLowerCase() === source.name.trim().toLowerCase())
  const canEdit = !readOnly && Boolean(linking?.onUpdateLink)

  return (
    <section className="dataset-workspace linked-dataset-workspace" aria-label={`Dataset ${source.name}`}>
      <div className="parameter-workspace-actions">
        <h3>{source.name} <span className="metric-badge">Linked data pool</span></h3>
        {pool && linking && <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onOpenDataPool(pool.id)}>Open data pool</button>}
        {onRequestRemove && <button type="button" className="btn btn-sm btn-danger" disabled={readOnly} onClick={() => onRequestRemove(source.name)}>Delete dataset</button>}
      </div>
      {state.kind === 'loading' && <p role="status">Loading data pool…</p>}
      {state.kind === 'failed' && (
        <p role="alert">
          Could not load the data pool.{' '}
          <button type="button" className="btn btn-sm btn-secondary" onClick={lookup.reload}>Try again</button>
        </p>
      )}
      {state.kind === 'unresolved' && (
        <p role="alert">
          This dataset links a data pool that must be chosen again (last known name: {source.pool_name || 'none'}). Creating a
          test or starting a replay is refused until it links a data pool of this project.
        </p>
      )}
      {state.kind === 'missing' && (
        <p role="alert">
          The data pool this dataset links is not in this project, or no longer exists (last known name: {source.pool_name || 'none'}).
          Creating a test or starting a replay is refused until it links another data pool.
        </p>
      )}
      {state.kind === 'archived' && <p role="alert">{poolName} is archived. Creating a test or starting a replay is refused while it is.</p>}
      {state.kind === 'empty' && <p role="alert">The data pool {poolName} has no active rows. Creating a test or starting a replay is refused until it has some.</p>}
      {state.kind === 'ready' && (
        <p>
          Rows come from the project data pool <strong>{poolName}</strong>
          {lookup.rowCount !== null && ` · ${lookup.rowCount.toLocaleString()} stored row${lookup.rowCount === 1 ? '' : 's'}`}. A test
          copies its active rows when it is created, and a replay reads up to its first 10,000 active rows. A scenario can supply
          different data under the name <code>{source.name}</code>.
          {parameters.length > 0 && <> {parameters.length} parameter{parameters.length === 1 ? ' reads' : 's read'} it.</>}
        </p>
      )}
      {compatibility && (compatibility.missing.length > 0 || compatibility.caseOnly.length > 0) && (
        <ul className="script-data-mismatch" role="status">
          {compatibility.missing.map(column => <li key={column}>The data pool has no column {column}, which this script reads.</li>)}
          {compatibility.caseOnly.map(([column, other]) => <li key={column}>The script reads {column}; the data pool spells it {other}.</li>)}
        </ul>
      )}
      {stale && refresh && (
        <p role="status">
          {[
            refresh.renamed ? `The data pool is now named ${refresh.renamed}.` : '',
            refresh.added.length ? `It has ${refresh.added.length} column${refresh.added.length === 1 ? '' : 's'} the link does not list: ${refresh.added.join(', ')}.` : '',
            refresh.removed.length ? `It no longer has ${refresh.removed.join(', ')}.` : '',
          ].filter(Boolean).join(' ')}{' '}
          {canEdit && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking!.onUpdateLink!(index, { columns: refresh.columns, pool_name: pool!.name })}>
              Update link
            </button>
          )}
        </p>
      )}
      <label className="linked-dataset-strategy">
        Row strategy
        <select value={strategy} disabled={!canEdit} onChange={event => linking?.onUpdateLink?.(index, { strategy: event.target.value })}>
          {STRATEGIES.map(option => <option key={option} value={option}>{STRATEGY_OPTION_LABELS[option] || option}</option>)}
        </select>
        <small>How steps that read {`{{data.${source.name}.<column>}}`} take rows from the copy a test makes. Rows are not used up across runs or scripts. Parameters use their own selection.</small>
      </label>
      <DatasetReadExplainer script={script} source={source} dataUsage={dataUsage} onShowParameter={onShowParameter} />
      {pool && (
        <dl className="linked-dataset-columns">
          <dt>Columns this script reads</dt>
          <dd>{read.length ? read.join(', ') : 'None yet'}</dd>
          <dt>Other columns in the data pool</dt>
          <dd>{lookup.columns.filter(column => !read.includes(column)).join(', ') || 'None'}</dd>
        </dl>
      )}
      {pool && lookup.preview.length > 0 && (
        <>
          <DataRowGrid
            label={`First rows of the data pool ${poolName}`}
            columns={lookup.columns}
            rows={lookup.preview.map(row => ({ id: row.id, values: row.data || {}, status: row.status && row.status !== 'active' ? `${row.status}: runs skip it` : undefined }))}
            disabled
          />
          <p className="linked-dataset-caption">
            {lookup.rowCount !== null && lookup.rowCount > lookup.preview.length
              ? `Showing the first ${Math.min(LINKED_PREVIEW_ROWS, lookup.preview.length)} of ${lookup.rowCount.toLocaleString()} stored rows.`
              : 'Showing every stored row.'}{' '}
            Preview values may contain sensitive test data. Edit rows in Test data.
          </p>
        </>
      )}
    </section>
  )
}
