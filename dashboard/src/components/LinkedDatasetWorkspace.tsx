import { useId, useMemo } from 'react'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { formatDateTime } from '../utils/dateTime'
import { isActiveDataPoolRowStatus } from './dataPoolRowStatus'
import { DatasetReadPopover } from './DatasetReadExplainer'
import FieldHelpTip from './ux/FieldHelpTip'
import { parameterReadsDataset } from './dslParameterCatalog'
import {
  datasetReadColumns,
  linkedDatasetState,
  sameDataset,
  linkRefresh,
  linkRunReadColumns,
  readColumnStatuses,
  unfilledColumnNote,
  refusedReadColumns,
  readColumnStatusLabel,
} from './linkedDatasetModel'
import type { LinkedColumns } from './referenceScopeModel'
import type { DataAliasUsage } from './scriptDataUsageModel'
import type { DataPoolManageAccess } from './useCanManageDataPools'
import type { PoolDeleteOffer } from './useScriptPoolSessionLedger'
import { STRATEGY_OPTION_LABELS } from './scriptEditorParameterDataModel'
import { LINKED_PREVIEW_ROWS, useLinkedDataPool } from './useLinkedDataPool'
import DataRowGrid from './ux/DataRowGrid'
import './LinkDataPoolDialog.css'
import { groupThousands } from '../utils/numberFormat'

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
  /** Whether the viewer may change data pools (create one, add a column); 'unknown' while the check runs. */
  manageAccess?: DataPoolManageAccess
  /** Checks the viewer's access again after a failed check. */
  retryManageAccess?: () => void
  /** Why no edit can land now (unapplied Source edits), or ''. Checked before shared data changes. */
  editBlocker?: () => string
  /** The linked dataset whose rows are being copied into the script, if any (by identity, not position). */
  copyingSource?: ScriptDataSource | null
  /** Whether a link is not in the saved script yet. */
  linkNotSaved?: (source: ScriptDataSource) => boolean
  /** Records a column this editor added to a data pool, for the leave prompt. */
  recordAddedColumn?: (column: { poolId: string; poolName: string; column: string }) => void
  /** Data pools this unsaved edit created that the script no longer links, and whether deleting each is offered. */
  sessionOffers?: PoolDeleteOffer[]
  onDeleteSessionPool?: (poolId: string) => void
  onKeepSessionPool?: (poolId: string) => void
  onRecheckSessionPool?: (poolId: string) => void
  /**
   * Starts linking a data pool as a new dataset; then runs with the link once
   * it is in the script. A refusal goes to onRefused when given (a dialog that
   * shows it itself), else to the editor.
   */
  onLinkNew?: (then?: (source: ScriptDataSource) => void, onRefused?: (message: string) => void) => void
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
  /** Starts linking a live table as a new dataset. */
  onLinkLiveTableNew?: () => void
  /** Starts linking a live table for a name the script reads but does not hold (table steps, say). */
  onLinkLiveTableAlias?: (alias: string) => void
  /** Starts changing the live table dataset at index. */
  onChangeLiveTable?: (index: number) => void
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
  const strategyId = useId()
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
  // A column no row fills has its own note (with Fill in values), worded as beside a parameter.
  const refusals = facts && state.kind !== 'archived' ? refusedReadColumns(statuses.filter(entry => entry.status !== 'empty'), facts, runRead) : []
  // A row runs skip may carry keys runs never read; the preview still shows them.
  const previewColumns = [...lookup.columns, ...[...new Set(lookup.preview.flatMap(row => Object.keys(row.data || {}).map(key => key.trim())))].filter(key => key && !lookup.columns.includes(key))]
  // With no active row nothing is known about the columns: the link keeps its own, and Update link is not offered.
  const refresh = usable && facts && facts.active_rows > 0 ? effective : null
  const columnsStale = Boolean(refresh && (refresh.added.length > 0 || refresh.removed.length > 0))
  // A rename is offered whatever the rows: the link's name for the data pool is the script's own.
  const renamed = pool && pool.name && pool.name !== (source.pool_name || '') ? pool.name : ''
  const strategy = (source.strategy || 'sequential').trim().toLowerCase() || 'sequential'
  const parameters = (script.parameters || []).filter(parameter => parameterReadsDataset(parameter) && (parameter.data_source || '').trim().toLowerCase() === source.name.trim().toLowerCase())
  const canEdit = !readOnly && Boolean(linking?.onUpdateLink)
  // The copy follows the dataset it started from, wherever it is in the list now.
  const copyingThis = Boolean(linking?.copyingSource && sameDataset(linking.copyingSource, source))
  // A column no active row fills is filled in in Test data.
  // Columns a run checks that no row fills (or none read so far): said as beside a parameter, with Fill in values.
  // Not beside an archived data pool or one with no active row read: an archived one, or one with
  // none at all, is refused first and says so; past a partial scan nothing is known of its columns.
  const unfilledNotes = state.kind === 'archived' || !facts || facts.active_rows === 0 ? [] : statuses
    .filter(entry => (entry.status === 'empty' || entry.status === 'unfilled') && runRead.includes(entry.column))
    .map(entry => unfilledColumnNote(entry.column, entry.status === 'empty'))

  return (
    <section className="dataset-workspace linked-dataset-workspace" aria-label={`Dataset ${source.name}`}>
      <div className="parameter-workspace-actions">
        <h3>{source.name} <span className="metric-badge">Linked data pool</span></h3>
        <DatasetReadPopover script={script} source={source} dataUsage={dataUsage} onShowParameter={onShowParameter} />
        {pool && linking && <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onOpenDataPool(pool.id)}>Open data pool</button>}
        {!readOnly && linking?.onChangeDataPool && <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onChangeDataPool!(index)}>Change data pool</button>}
        {!readOnly && pool && state.kind === 'ready' && linking?.onCopyIntoScript && (
          <button
            type="button"
            className="btn btn-sm btn-secondary"
            disabled={Boolean(linking.copyingSource)}
            aria-busy={copyingThis}
            onClick={() => linking.onCopyIntoScript!(index)}
          >
            {copyingThis ? 'Copying rows…' : 'Copy into this script'}
          </button>
        )}
        {!readOnly && onRequestRemove && <button type="button" className="btn btn-sm btn-danger" onClick={() => onRequestRemove(source.name)}>Delete dataset</button>}
      </div>
      {linking?.linkNotSaved?.(source) && (
        <p className="new-test-inline-note" role="status">
          This link is not saved yet. Save the script to keep it; the data pool stays in Test data either way.
        </p>
      )}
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
      {unfilledNotes.length > 0 && (
        <p className="linked-dataset-unfilled">
          <span role="status">{unfilledNotes.join(' ')}</span>{' '}
          {linking && pool && <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking.onOpenDataPool(pool.id)}>Fill in values</button>}
        </p>
      )}
      {state.kind === 'ready' && (
        <p>
          Rows come from the project data pool <strong>{poolName}</strong>
          {lookup.rowCount !== null && ` · ${groupThousands(lookup.rowCount)} stored row${lookup.rowCount === 1 ? '' : 's'}`}. A test
          copies its active rows when it is created, and a replay reads up to its first 10,000 active rows. A scenario can supply
          different data under the name <code>{source.name}</code>.
          {parameters.length > 0 && <> {parameters.length} parameter{parameters.length === 1 ? ' reads' : 's read'} it.</>}
        </p>
      )}
      {(columnsStale || renamed) && (
        <p>
          <span role="status">
            {[
              renamed ? `The data pool is now named ${renamed}.` : '',
              refresh?.added.length ? `It has ${refresh.added.length} column${refresh.added.length === 1 ? '' : 's'} the link does not list: ${refresh.added.join(', ')}.` : '',
              refresh?.removed.length ? `It no longer has ${refresh.removed.join(', ')}.` : '',
            ].filter(Boolean).join(' ')}
          </span>{' '}
          {canEdit && columnsStale && refresh && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking!.onUpdateLink!(index, { columns: refresh.columns })}>
              Update columns
            </button>
          )}
          {canEdit && renamed && (
            <>{' '}<button type="button" className="btn btn-sm btn-secondary" onClick={() => linking!.onUpdateLink!(index, { pool_name: renamed })}>
              Use the new name
            </button></>
          )}
        </p>
      )}
      <div className="linked-dataset-strategy" data-datasource-field="strategy">
        <div className="field-label-with-help">
          <label htmlFor={strategyId}>Row strategy</label>
          <FieldHelpTip label="About linked row strategy" title="Row strategy">
            How steps that read {`{{data.${source.name}.<column>}}`} take rows from the copy a test makes. Rows are not used up across runs or scripts. Parameters use their own selection.
          </FieldHelpTip>
        </div>
        <select id={strategyId} aria-label="Row strategy" value={strategy} disabled={!canEdit} onChange={event => linking?.onUpdateLink?.(index, { strategy: event.target.value })}>
          {STRATEGIES.map(option => <option key={option} value={option}>{STRATEGY_OPTION_LABELS[option] || option}</option>)}
        </select>
      </div>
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
            rows={lookup.preview.map(row => ({ id: row.id, values: row.data || {}, status: isActiveDataPoolRowStatus(row.status) ? undefined : `${(row.status || '').trim()}, skipped by runs` }))}
            disabled
          />
          <p className="linked-dataset-caption">
            {lookup.rowCount !== null && lookup.rowCount > lookup.preview.length
              ? `Showing the first ${Math.min(LINKED_PREVIEW_ROWS, lookup.preview.length)} of ${groupThousands(lookup.rowCount)} stored rows.`
              : 'Showing every stored row.'}{' '}
            Preview values may contain sensitive test data. Edit rows in Test data.
          </p>
        </>
      )}
    </section>
  )
}
