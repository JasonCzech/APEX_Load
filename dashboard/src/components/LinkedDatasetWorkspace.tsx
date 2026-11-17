import { useMemo } from 'react'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import DatasetReadExplainer from './DatasetReadExplainer'
import {
  datasetReadColumns,
  isActiveDataPoolRow,
  linkCompatibility,
  linkedDatasetState,
  linkRefresh,
} from './linkedDatasetModel'
import type { DataAliasUsage } from './scriptDataUsageModel'
import type { DataPoolManageAccess } from './useCanManageDataPools'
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
  /** Data pools made while editing this script (Move rows); their links say so. */
  createdDataPools?: ReadonlySet<string>
  /** Whether the viewer may change data pools (create one, add a column); 'unknown' while the check runs. */
  manageAccess?: DataPoolManageAccess
  /** The linked dataset whose rows are being copied into the script, if any. */
  copyingIndex?: number | null
  /** Starts linking a data pool as a new dataset; then runs with the link once it is in the script. */
  onLinkNew?: (then?: (source: ScriptDataSource) => void) => void
  /** Links a data pool as a new dataset and points the saved parameter at index to it, in one edit. */
  onLinkForParameter?: (parameterIndex: number) => void
  /** Starts replacing the rows of the local dataset at index with a data pool. */
  onReplaceWithDataPool?: (index: number, preselectPoolId?: string) => void
  /** Starts moving the link at index to another data pool. */
  onChangeDataPool?: (index: number) => void
  /** Copies the linked data pool's active rows into the script, unlinking it. */
  onCopyIntoScript?: (index: number) => void
  /** Starts linking a data pool for a name the script reads but does not hold. */
  onLinkAlias?: (alias: string) => void
  /** Opens the data pool in Test data. */
  onOpenDataPool: (poolId: string) => void
  /**
   * Saves new values into the link at index (strategy, columns, pool_name), with undo history.
   * With `expected`, refuses (answers false) when the dataset at index is no longer that one; with
   * `parameter`, points that saved parameter at a column in the same edit.
   */
  onUpdateLink?: (
    index: number,
    patch: Partial<ScriptDataSource>,
    options?: { expected?: ScriptDataSource; parameter?: { index: number; name: string; column: string } },
  ) => boolean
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
  // Columns the script reads that the data pool lists but no previewed active row fills.
  const activePreview = lookup.preview.filter(isActiveDataPoolRow)
  const previewCoversAll = lookup.rowCount !== null && lookup.rowCount <= lookup.preview.length
  const unfilled = pool && activePreview.length > 0
    ? read.filter(column => lookup.columns.includes(column) && !activePreview.some(row => (row.data?.[column] || '').trim() !== ''))
    : []

  return (
    <section className="dataset-workspace linked-dataset-workspace" aria-label={`Dataset ${source.name}`}>
      <div className="parameter-workspace-actions">
        <h3>{source.name} <span className="metric-badge">Linked data pool</span></h3>
        {pool && linking && <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onOpenDataPool(pool.id)}>Open data pool</button>}
        {!readOnly && linking?.onChangeDataPool && <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onChangeDataPool!(index)}>Change data pool</button>}
        {!readOnly && pool && state.kind === 'ready' && linking?.onCopyIntoScript && (
          <button
            type="button"
            className="btn btn-sm btn-secondary"
            disabled={linking.copyingIndex != null}
            aria-busy={linking.copyingIndex === index}
            onClick={() => linking.onCopyIntoScript!(index)}
          >
            {linking.copyingIndex === index ? 'Copying rows…' : 'Copy into this script'}
          </button>
        )}
        {onRequestRemove && <button type="button" className="btn btn-sm btn-danger" disabled={readOnly} onClick={() => onRequestRemove(source.name)}>Delete dataset</button>}
      </div>
      {source.pool_id && linking?.createdDataPools?.has(source.pool_id) && (
        <p className="new-test-inline-note" role="status">
          You created this data pool while editing this script. It stays in Test data even if this change is undone or
          never saved.
        </p>
      )}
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
      {unfilled.length > 0 && (
        <p role="status">
          {previewCoversAll
            ? `No row has a value for ${unfilled.join(', ')} yet. Creating a test or starting a replay is refused until ${unfilled.length === 1 ? 'it is' : 'they are'} filled in.`
            : `None of the first ${activePreview.length} active row${activePreview.length === 1 ? '' : 's'} has a value for ${unfilled.join(', ')}.`}{' '}
          {linking && pool && <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onOpenDataPool(pool.id)}>Fill in values</button>}
        </p>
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
            rows={lookup.preview.map(row => ({ id: row.id, values: row.data || {}, status: isActiveDataPoolRow(row) ? undefined : `${row.status}: runs skip it` }))}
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
