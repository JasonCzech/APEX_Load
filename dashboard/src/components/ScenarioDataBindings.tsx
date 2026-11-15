import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useApi } from '../hooks/useApi'
import type { ScenarioDataPoolBinding, SharedDataPool, SharedDataPoolRow, StoredScript } from '../types'
import type { DataPoolImportResult } from '../hooks/api/useScriptApi'
import { getErrorMessage } from '../utils/errorUtils'
import ImportDropzone from './ImportDropzone'
import { describeWorking } from './dropIngestFeedback'
import { DATA_TABLE_CHOICES, SNAPSHOT_STRATEGY_CHOICES, aliasForPool, bindingColumns, bindingForNeed, dataBindingMismatches, dataPoolColumnNames, dataTableChoice, isUntouchedDataBinding, liveBindingSummary, scenarioDataNeeds, scenarioDataRequirements, snapshotStrategyChoice, tableChoicePatch, touchedDataBindingErrors, type DataTableChoice, type ScenarioDataNeed } from './scenarioDataBindingModel'
import { useDslActionCatalog } from './dslActionCatalog'
import { useProjectLiveTables } from './useProjectLiveTables'
import DataRowGrid from './ux/DataRowGrid'
import EmptyState from './ux/EmptyState'
import { orderedGridColumns } from './ux/dataRowGridModel'
import SharedAssetsDialog from './SharedAssetsDialog'
import ScenarioScriptData from './ScenarioScriptData'
import LiveTableBindingOptions from './LiveTableBindingOptions'
import ProjectLiveTableBinding from './ProjectLiveTableBinding'

function PoolPreview({ binding, required, canManage, canEditPool, poolColumns, projectId, onPoolChanged }: { binding: ScenarioDataPoolBinding; required: string[]; canManage: boolean; canEditPool: boolean; poolColumns: string[]; projectId?: string; onPoolChanged?: () => void }) {
  const api = useApi()
  const [open, setOpen] = useState(false)
  // The pool open in Shared assets over the builder, which keeps its place.
  const [editing, setEditing] = useState(false)
  const [rows, setRows] = useState<SharedDataPoolRow[]>([])
  const [total, setTotal] = useState<number | null>(null)
  const [error, setError] = useState('')
  const [file, setFile] = useState<File | null>(null)
  const [inspection, setInspection] = useState<DataPoolImportResult | null>(null)
  const [busy, setBusy] = useState(false)
  // What the dropzone says while the CSV is being previewed or imported.
  const [workingLabel, setWorkingLabel] = useState('')
  const [revision, setRevision] = useState(0)
  const [notice, setNotice] = useState('')
  const mounted = useRef(true)
  useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])
  useEffect(() => {
    if (!open || !binding.pool_id) return
    let cancelled = false
    setRows([]); setTotal(null); setError('')
    api.getDataPool(binding.pool_id, { limit: 5, offset: 0 }).then(result => {
      if (cancelled) return
      setRows(result.rows || []); setTotal(result.total ?? result.count ?? null)
    }).catch(cause => { if (!cancelled) setError(getErrorMessage(cause, 'Unable to preview data.')) })
    return () => { cancelled = true }
  }, [api, binding.pool_id, open, revision])
  const importRows = async (dryRun: boolean) => {
    if (!file || busy || !canManage) return
    setBusy(true); setWorkingLabel(describeWorking(dryRun ? 'Previewing' : 'Importing', file.name)); setError(''); setNotice('')
    try {
      const result = await api.importDataPoolRows(binding.pool_id, file, { mode: 'append', delimiter: 'auto', header: true, dryRun })
      if (!mounted.current) return
      if (dryRun) setInspection(result)
      else { setInspection(null); setFile(null); setRevision(value => value + 1); setNotice(`Imported ${result.imported ?? result.row_count ?? 0} rows.`) }
    } catch (cause) { if (mounted.current) setError(`${getErrorMessage(cause, 'Unable to import rows.')} After a network error, check the data pool rows before retrying to avoid duplicate imports.`) }
    finally { if (mounted.current) { setBusy(false); setWorkingLabel('') } }
  }
  const columns = [...new Set([...required, ...orderedGridColumns(poolColumns, rows.map(row => row.data))])]
  return <details onToggle={event => setOpen(event.currentTarget.open)}><summary>Preview rows and import CSV</summary>
    {open && <>
      <p>{total === null ? 'Row count not verified' : `${total} rows in data pool`}. Showing at most 5 rows; preview values may contain sensitive test data.</p>
      {total === 0 && <p role="status">{binding.access_mode === 'live' ? 'This data pool is empty. The live table starts empty if no rows are added before launch; producers can add runtime rows.' : 'This data pool is empty. Add rows before configuring a run.'}</p>}
      {required.length > 0 && <p>Required columns: {required.join(', ')}. {rows.some(row => required.some(column => !(column in row.data))) ? 'Some preview rows are missing required columns.' : 'Validate the full data pool before execution; the preview is only a sample.'}</p>}
      {!!rows.length && <DataRowGrid label={`Rows for ${binding.alias}`} columns={columns} rows={rows.map(row => ({ id: row.id, values: row.data }))} />}
      {canEditPool && projectId && <p><button type="button" className="btn btn-secondary btn-sm" onClick={() => setEditing(true)}>Edit this data pool&apos;s rows</button></p>}
      {editing && projectId && <SharedAssetsDialog projectId={projectId} section="test-data" resourceId={binding.pool_id} onClose={() => {
        setEditing(false)
        // Back from the pool: show its rows and columns as they are now.
        setRevision(value => value + 1)
        onPoolChanged?.()
      }} />}
      <fieldset disabled={busy || !canManage}><legend>Append rows from CSV</legend>{!canManage && <p>Importing rows requires data-pool management permission.</p>}<p>Use a header row with column names. Preview the import before adding rows to the data pool.</p>
        <ImportDropzone dropHint="Drop a CSV with a header row" accept=".csv,.tsv" file={file} onFile={next => { setFile(next); setInspection(null); setNotice('') }} onError={setError} disabled={busy} workingLabel={workingLabel} />
        {file && <button type="button" className="btn btn-secondary" disabled={busy} onClick={() => void importRows(true)}>Preview CSV import</button>}
        {inspection && <><p>{inspection.row_count ?? 0} rows · Columns: {inspection.columns.join(', ')}</p>
          {inspection.warnings?.map(warning => <p key={warning}>{warning}</p>)}
          {inspection.append_warning && <p role="alert">{inspection.append_warning}</p>}
          {required.some(column => !inspection.columns.includes(column)) && <p role="alert">CSV is missing required columns: {required.filter(column => !inspection.columns.includes(column)).join(', ')}</p>}
          <div className="data-table"><table aria-label="CSV data preview"><thead><tr>{inspection.columns.map(column => <th key={column}>{column}</th>)}</tr></thead><tbody>{inspection.sample_rows?.slice(0, 5).map((row, index) => <tr key={index}>{inspection.columns.map(column => <td key={column}>{row[column] ?? 'Missing'}</td>)}</tr>)}</tbody></table></div>
          <button type="button" className="btn btn-primary" disabled={busy || !!inspection.append_warning || required.some(column => !inspection.columns.includes(column))} onClick={() => void importRows(false)}>Import rows into data pool</button></>}
      </fieldset>
      {notice && <p role="status">{notice}</p>}{error && <p role="alert" className="settings-error-inline">{error}</p>}
    </>}
  </details>
}
/** What each alias the scripts need is, and whether a binding supplies it. */
function DataNeeds({ needs, bindings, onBind }: { needs: ScenarioDataNeed[]; bindings: ScenarioDataPoolBinding[]; onBind: (need: ScenarioDataNeed) => void }) {
  const { catalog } = useDslActionCatalog()
  const variants = catalog?.actions.find(action => action.type === 'live_table')?.variants || []
  const operation = (value: string) => variants.find(variant => variant.value === value)?.label || value
  return <section className="scenario-data-needs" aria-label="Data the scripts need">
    <h4>Data the scripts need</h4>
    <ul>{needs.map(need => {
      const binding = bindings.find(candidate => candidate.alias === need.alias)
      const steps = [...need.operations, ...need.nativeOperations.filter(value => !need.operations.includes(value))]
      return <li key={need.alias}>
        <div className="scenario-data-need-head">
          <code>{need.alias}</code>
          <span>{binding ? `Bound: ${DATA_TABLE_CHOICES.find(choice => choice.value === dataTableChoice(binding))!.label.toLowerCase()}` : 'Not bound'}</span>
          {!binding && <button type="button" className="btn btn-sm btn-secondary" aria-label={`Bind ${need.alias}`} onClick={() => onBind(need)}>Bind</button>}
        </div>
        <small>
          Used by {need.scripts.join(', ')}
          {need.columns.length > 0 && <> · columns {need.columns.join(', ')}</>}
          {steps.length > 0 && <> · table steps: {steps.map(operation).join(', ')}</>}
          {need.readsEachIteration && <> · reads a row each iteration</>}
        </small>
      </li>
    })}</ul>
  </section>
}

const DEFAULT_TABLE_CHOICES: DataTableChoice[] = ['snapshot', 'run', 'project']
const DEFAULT_EMPTY_TEXT = 'No data bindings. Scripts use their own data sources unless a binding supplies the alias they reference.'

export default function ScenarioDataBindings({ bindings, pools, scripts, onChange, canManage, canManageLiveOutput = false, projectId, onPoolsChanged, hideNeeds = false, hideScriptData = false, tableChoices = DEFAULT_TABLE_CHOICES, disabled = false, emptyText = DEFAULT_EMPTY_TEXT, addLabel = 'Add data binding' }: {
  projectId?: string
  bindings: ScenarioDataPoolBinding[]; pools: SharedDataPool[]; scripts: StoredScript[];
  onChange: (bindings: ScenarioDataPoolBinding[]) => void; canManage: boolean; canManageLiveOutput?: boolean
  /** A pool may have changed in Shared assets: the builder reloads its pools. */
  onPoolsChanged?: () => void
  hideNeeds?: boolean
  hideScriptData?: boolean
  tableChoices?: DataTableChoice[]
  disabled?: boolean
  emptyText?: string
  addLabel?: string
}) {
  const api = useApi()
  const choiceName = useId()
  const scriptScope = JSON.stringify(scripts.map(script => [script.id, script.version]))
  const scriptRefs = useRef(scripts)
  scriptRefs.current = scripts
  const [scriptDetails, setScriptDetails] = useState<{ scope: string; scripts: StoredScript[]; unavailable: number } | null>(null)
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    let cancelled = false
    void (async () => {
      const details: StoredScript[] = []; let unavailable = 0
      for (const script of scriptRefs.current) {
        if (cancelled) return
        try { const detail = script.script ? script : await api.getScript(script.id); if (detail.script) details.push(detail); else unavailable++ } catch { unavailable++ }
      }
      if (!cancelled) setScriptDetails({ scope: scriptScope, scripts: details, unavailable })
    })()
    return () => { cancelled = true }
  }, [api, scriptScope, retry])
  const currentDetails = scriptDetails?.scope === scriptScope ? scriptDetails : null
  const requirements = useMemo(() => scenarioDataRequirements(currentDetails?.scripts || []), [currentDetails])
  const needs = useMemo(() => scenarioDataNeeds(currentDetails?.scripts || []), [currentDetails])
  const projectTables = useProjectLiveTables(projectId, bindings.some(binding => binding.scope === 'project'))
  const update = (index: number, patch: Partial<ScenarioDataPoolBinding>) => onChange(bindings.map((binding, i) => i === index ? { ...binding, ...patch } : binding))
  const poolColumns = (binding: ScenarioDataPoolBinding) => dataPoolColumnNames(pools.find(pool => pool.id === binding.pool_id))
  // Picking a pool names the binding after it, unless the alias was typed.
  const selectPool = (index: number, poolId: string) => {
    const binding = bindings[index]
    const others = bindings.flatMap((candidate, i) => i === index ? [] : [candidate.alias])
    const previous = pools.find(pool => pool.id === binding.pool_id)
    const automatic = !binding.alias || (previous !== undefined && binding.alias === aliasForPool(previous.name, others))
    const pool = pools.find(candidate => candidate.id === poolId)
    update(index, automatic && pool ? { pool_id: poolId, alias: aliasForPool(pool.name, others) } : { pool_id: poolId })
  }
  return <div className="scenario-data-editor">
    <fieldset className="scenario-data-editor-fields" disabled={disabled}>
    {!currentDetails ? <p role="status">Checking script data references…</p> : currentDetails.unavailable > 0 && <p role="status">Data requirements could not be inspected for {currentDetails.unavailable} scripts. Review them in Scripts before running.</p>}
    <p>Bindings are shared across scenario groups. Reference a column with <code>{'{{data.customers.email}}'}</code>. Each alias identifies one data binding.</p>
    {!hideNeeds && needs.length > 0 && <DataNeeds needs={needs} bindings={bindings} onBind={need => onChange([...bindings, bindingForNeed(need)])} />}
    {touchedDataBindingErrors(bindings).map(error => <p key={error} role="alert" className="settings-error-inline">{error}</p>)}
    {bindings.length === 0 && <EmptyState compact title={emptyText} />}
    {bindings.map((binding, index) => {
      const need = needs.find(candidate => candidate.alias === binding.alias)
      const columns = poolColumns(binding)
      const projectTable = binding.scope === 'project' ? projectTables.tables.find(table => table.id === binding.project_table_id) : undefined
      const mismatches = dataBindingMismatches(binding, need, { columns: bindingColumns(binding, columns, projectTable?.columns), kind: projectTable?.profile })
      return <fieldset key={index} data-binding-alias={binding.alias}><legend>Data binding {index + 1}</legend>
      {!tableChoices.includes(dataTableChoice(binding)) ? (
        <p className="scenario-data-readonly">{liveBindingSummary(binding)} — kept as saved; it cannot be changed here.</p>
      ) : (
        <>
      <div className="settings-grid">
      {binding.scope !== 'project' && <label><span>Data pool</span><select disabled={binding.access_mode === 'live' && ['empty', 'original_seed'].includes(binding.live_options?.seed_policy || '')} value={binding.pool_id} onChange={event => event.target.value ? selectPool(index, event.target.value) : update(index, { pool_id: '', pool_name: undefined })}><option value="">Select a data pool</option>{!pools.some(pool => pool.id === binding.pool_id) && binding.pool_id && <option value={binding.pool_id}>Unavailable data pool — choose a replacement</option>}{pools.map(pool => <option key={pool.id} value={pool.id}>{pool.name}</option>)}</select></label>}
      <label><span>Alias</span><input value={binding.alias} onChange={event => update(index, { alias: event.target.value })} placeholder="customers" /></label>
      {binding.access_mode !== 'live' && <label><span>Selection strategy</span><select value={binding.selection_strategy} onChange={event => update(index, { selection_strategy: event.target.value as ScenarioDataPoolBinding['selection_strategy'] })}>{SNAPSHOT_STRATEGY_CHOICES.map(choice => <option key={choice.value} value={choice.value}>{choice.label}</option>)}</select></label>}
      </div>
      <fieldset className="scenario-data-table-choice"><legend>Table</legend>
        {DATA_TABLE_CHOICES.filter(choice => tableChoices.includes(choice.value)).map(choice => <label key={choice.value}><input type="radio" name={`${choiceName}-${index}`} value={choice.value} checked={dataTableChoice(binding) === choice.value} onChange={() => update(index, tableChoicePatch(binding, choice.value, columns, need))} /><span><strong>{choice.label}</strong> <small>{choice.lifetime}</small></span></label>)}
      </fieldset>
      {mismatches.map(problem => <p key={problem} className="scenario-data-mismatch" role="status">{problem}</p>)}
      {isUntouchedDataBinding(binding) && <p className="new-test-inline-note">Choose a data pool, or a live table above.</p>}{binding.access_mode === 'live' ? binding.scope === 'project' ? <ProjectLiveTableBinding projectId={projectId} binding={binding} tablesState={projectTables} onChange={patch => update(index, patch)} /> : <LiveTableBindingOptions binding={binding} canManage={canManageLiveOutput} knownColumns={[...new Set([...(need?.columns || []), ...columns])]} onChange={patch => update(index, patch)} /> : <p>{snapshotStrategyChoice(binding.selection_strategy).help} Rows are snapshotted when the run is created.</p>}
        </>
      )}
      <button type="button" className="btn btn-ghost" onClick={() => onChange(bindings.filter((_, i) => i !== index))}>Remove binding {index + 1}</button>
      {binding.pool_id && !(binding.access_mode === 'live' && ['empty', 'original_seed'].includes(binding.live_options?.seed_policy || '')) && <PoolPreview canManage={canManage} canEditPool={canManageLiveOutput} key={binding.pool_id} binding={binding} poolColumns={columns} required={[...(requirements.get(binding.alias) || [])]} projectId={projectId} onPoolChanged={onPoolsChanged} />}
    </fieldset>
    })}
    <button type="button" className="btn btn-secondary" onClick={() => onChange([...bindings, { pool_id: '', alias: '', access_mode: 'read_only', selection_strategy: 'sequential' }])}>{addLabel}</button>
    {!hideScriptData && <ScenarioScriptData scripts={scripts} details={currentDetails?.scripts || []} loading={!currentDetails} unavailable={currentDetails?.unavailable || 0} onRetry={() => { setScriptDetails(null); setRetry(value => value + 1) }} />}
    </fieldset>
  </div>
}
