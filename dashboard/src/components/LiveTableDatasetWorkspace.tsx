import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import { isProjectLiveTableDataset, liveTableDatasetSubtitle } from './liveTableDatasetLabels'
import { parameterReadsDataset } from './dslParameterCatalog'
import type { DataAliasUsage } from './scriptDataUsageModel'

const SELECTION_LABELS: Record<string, string> = {
  manual: 'Only explicit table steps',
  next: 'Read the next row',
  pop: 'Remove the next row',
  lease: 'Lease a work item',
}
function emptyPolicyLabel(link: NonNullable<ScriptDataSource['live_table']>): string {
  if (link.empty_policy === 'skip') return 'Skip the iteration'
  if (link.empty_policy === 'wait') return `Wait up to ${link.wait_ms || 10000} ms, then error`
  return 'End the VUser with an error'
}

const END_LABELS: Record<string, string> = {
  discard: 'Discard runtime changes',
  save_as_new: 'Save as a new data pool',
  write_back: 'Write back if the source data pool is unchanged',
}

/** A live table dataset: where its rows come from, how each iteration uses it, and what reads it. */
export default function LiveTableDatasetWorkspace({
  script,
  index,
  source,
  linking,
  readOnly,
  dataUsage,
  onRequestRemove,
  onShowParameter,
}: {
  script: ScriptDefinition
  index: number
  source: ScriptDataSource
  linking: DataPoolLinking | undefined
  readOnly: boolean
  dataUsage?: DataAliasUsage[]
  onRequestRemove?: (name: string) => void
  onShowParameter: (index: number) => void
}) {
  const link = source.live_table || {}
  const project = isProjectLiveTableDataset(source)
  const key = source.name.trim().toLowerCase()
  const usage = dataUsage?.find(item => item.alias.trim().toLowerCase() === key)
  const parameters = (script.parameters || [])
    .map((parameter, at) => ({ parameter, at }))
    .filter(({ parameter }) => parameterReadsDataset(parameter) && (parameter.data_source || '').trim().toLowerCase() === key)
  const unchosen = project ? !(link.project_table_id || '').trim() : (link.seed_policy || '') !== 'empty' && !(source.pool_id || '').trim()
  const canChange = !readOnly && Boolean(linking?.onChangeLiveTable)
  const facts: [string, string][] = project
    ? [
      ['Table', liveTableDatasetSubtitle(source)],
      ['At each iteration', SELECTION_LABELS[link.selection || 'manual'] || link.selection || ''],
      ['When no row is available', emptyPolicyLabel(link)],
    ]
    : [
      ['Table', 'A live table for each run, shared by its groups and load generators'],
      ['Starting data', (link.seed_policy || '') === 'empty' ? 'Empty' : source.pool_id ? `Data pool ${source.pool_name || source.pool_id}` : 'Data pool not chosen yet'],
      ['Table behavior', (link.profile || 'native_queue') === 'vts_columns' ? 'Shared columns' : 'Work queue'],
      ['At each iteration', SELECTION_LABELS[link.selection || 'manual'] || link.selection || ''],
      ['When no row is available', emptyPolicyLabel(link)],
      ['When the run ends', END_LABELS[link.end_mode || 'discard'] || link.end_mode || ''],
      ['Recovery', (link.durability || 'memory') === 'durable' ? 'Durable recovery' : 'Memory only'],
    ]
  return (
    <section className="dataset-workspace" aria-label={`Live table ${source.name}`}>
      <div className="dataset-workspace-header">
        <div className="dataset-workspace-title-group">
          <h3>{source.name} <span className="ux-type-chip ux-type-chip--accent">Live table</span></h3>
          <p className="dataset-workspace-subtitle">{liveTableDatasetSubtitle(source)}</p>
        </div>
        <div className="parameter-workspace-actions">
          {canChange && <button type="button" className="btn btn-sm btn-secondary" onClick={() => linking!.onChangeLiveTable!(index)}>Change table…</button>}
          {!project && source.pool_id && linking && <button type="button" className="btn btn-sm btn-ghost" onClick={() => linking.onOpenDataPool(source.pool_id!)}>Open data pool</button>}
          {!readOnly && onRequestRemove && <button type="button" className="btn btn-sm btn-danger" onClick={() => onRequestRemove(source.name)}>Remove link</button>}
        </div>
      </div>
      {unchosen && (
        <p role="status" className="new-test-inline-note">
          {project ? 'Its project live table is not chosen in this project yet.' : 'Its starting data pool is not chosen in this project yet.'} Runs refuse it until it is.
          {canChange && <>{' '}<button type="button" className="btn btn-sm btn-ghost" onClick={() => linking!.onChangeLiveTable!(index)}>Choose again</button></>}
        </p>
      )}
      <dl className="live-table-dataset-facts">
        {facts.map(([term, value]) => <div key={term}><dt>{term}</dt><dd>{value}</dd></div>)}
        {!project && <div><dt>Columns</dt><dd>{(source.columns || []).length ? (source.columns || []).join(', ') : 'From the starting data pool'}</dd></div>}
      </dl>
      <p>Runs provision this table; Debug replays an isolated copy{!project && source.pool_id ? ' with up to 256 rows sampled from the data pool' : ''}. A plan entry or run can supply its own table under this name.</p>
      {usage && usage.steps.length > 0 && <p>Table steps: {usage.steps.map(step => step.name || step.operation).join(', ')}.</p>}
      {parameters.length > 0 && (
        <p>
          Read by parameters:{' '}
          {parameters.map(({ parameter, at }, position) => (
            <span key={parameter.name}>
              {position > 0 && ', '}
              <button type="button" className="link-button" onClick={() => onShowParameter(at)}>{parameter.name}</button>
            </span>
          ))}
        </p>
      )}
    </section>
  )
}
