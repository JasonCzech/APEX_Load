import { useMemo } from 'react'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { formatDateTime } from '../utils/dateTime'
import { isActiveDataPoolRowStatus } from './dataPoolRowStatus'
import DatasetReadExplainer from './DatasetReadExplainer'
import {
  datasetReadColumns,
  linkedDatasetState,
  linkRefresh,
  linkRunReadColumns,
  readColumnStatuses,
  refusedReadColumns,
  readColumnStatusLabel,
} from './linkedDatasetModel'
import type { LinkedColumns } from './referenceScopeModel'
import type { DataAliasUsage } from './scriptDataUsageModel'
import { STRATEGY_OPTION_LABELS } from './scriptEditorParameterDataModel'
import { LINKED_PREVIEW_ROWS, useLinkedDataPool } from './useLinkedDataPool'
import DataRowGrid from './ux/DataRowGrid'
import './LinkDataPoolDialog.css'

const STRATEGIES = ['sequential', 'random', 'unique', 'pop']
const LOAD_FAILED = 'Could not load the data pool.'

/** The load failure with its reason, when the read gave one. */
function loadFailedText(message: string): string {
  const reason = message.trim().replace(/\.+$/, '')
  return reason && `${reason}.` !== LOAD_FAILED ? `Could not load the data pool: ${reason}.` : LOAD_FAILED
}

/** What the editor offers a linked dataset. */
export interface DataPoolLinking {
  projectId: string
  /** Changes when a data pool may have changed (Test data was open); linked views read again. */
  refreshKey?: number
  /** What steps can read from each link's data pool now (useLinkedDataPools), for column pickers. */
  linkedColumns?: LinkedColumns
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
  // The columns a run checks (the controller's rule), and any others the editor sees the script read.
  const runRead = useMemo(() => linkRunReadColumns(script, source.name), [script, source.name])
  const read = useMemo(() => [...new Set([...datasetReadColumns(script, source.name), ...runRead])], [runRead, script, source.name])
  const usable = state.kind === 'ready' || state.kind === 'empty'
  const facts = pool ? lookup.facts : null
  const effective = pool && facts ? linkRefresh(source, pool, facts) : null
  const statuses = facts ? readColumnStatuses(read, facts) : []
  // An archived data pool is refused for that first; its columns are not the reason.
  const refusals = facts && state.kind !== 'archived' ? refusedReadColumns(statuses, facts, runRead) : []
  // A row runs skip may carry keys runs never read; the preview still shows them.
  const previewColumns = [...lookup.columns, ...[...new Set(lookup.preview.flatMap(row => Object.keys(row.data || {}).map(key => key.trim())))].filter(key => key && !lookup.columns.includes(key))]
  // With no active row nothing is known about the columns: the link keeps its own, and Update link is not offered.
  const refresh = usable && facts && facts.active_rows > 0 ? effective : null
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
          {loadFailedText(state.message)}{' '}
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
      {refusals.length > 0 && (
        <div className="linked-dataset-refusals" role="status">
          <p>Creating a test is refused until these are fixed:</p>
          <ul aria-label="Columns a run will refuse">
            {refusals.map(refusal => <li key={refusal}>{refusal}</li>)}
          </ul>
          <p>A replay reads only the first active rows, so it is refused for these too, and for a column those rows leave blank.</p>
        </div>
      )}
      {state.kind === 'ready' && (
        <p>
          Rows come from the project data pool <strong>{poolName}</strong>
          {lookup.rowCount !== null && ` · ${lookup.rowCount.toLocaleString()} stored row${lookup.rowCount === 1 ? '' : 's'}`}. A test
          copies its active rows when it is created, and a replay reads up to its first 10,000 active rows. A scenario can supply
          different data under the name <code>{source.name}</code>.
          {parameters.length > 0 && <> {parameters.length} parameter{parameters.length === 1 ? ' reads' : 's read'} it.</>}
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
          <dt>Data pool settings updated</dt>
          <dd>{formatDateTime(pool.updated_at)}</dd>
          <dt>Columns this script reads</dt>
          <dd>
            {statuses.length ? (
              <ul className="linked-dataset-read-columns" aria-label="Columns this script reads">
                {statuses.map(entry => (
                  <li key={entry.column} className={`linked-dataset-read-column is-${entry.status}`}>
                    <code>{entry.column}</code> <span>{readColumnStatusLabel(entry)}</span>
                  </li>
                ))}
              </ul>
            ) : 'None yet'}
          </dd>
          <dt>Other columns in the data pool</dt>
          <dd>{lookup.columns.filter(column => !read.includes(column)).join(', ') || 'None'}</dd>
        </dl>
      )}
      {pool && lookup.preview.length > 0 && (
        <>
          <DataRowGrid
            label={`First rows of the data pool ${poolName}`}
            columns={previewColumns}
            rows={lookup.preview.map(row => ({ id: row.id, values: row.data || {}, status: isActiveDataPoolRowStatus(row.status) ? undefined : `${(row.status || '').trim()}: runs skip it` }))}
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
