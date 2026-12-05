import { useId, useMemo, useRef, useState } from 'react'

import type { ScenarioDataPoolBinding } from '../types/dataPools'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import LiveTableBindingOptions from './LiveTableBindingOptions'
import ProjectLiveTableBinding from './ProjectLiveTableBinding'
import { bindingColumns, dataBindingMismatches, tableChoicePatch, type ScenarioDataNeed } from './scenarioDataBindingModel'
import { bindingFromLiveTableDataset, liveTableDatasetFromBinding, liveTableDatasetProblems } from './scriptLiveTableModel'
import { scriptDataUsage, type DataAliasUsage } from './scriptDataUsageModel'
import type { DataPoolManageAccess } from './useCanManageDataPools'
import { useDataPools } from './useDataPools'
import { useProjectLiveTables } from './useProjectLiveTables'
import ModalDialog from './ux/ModalDialog'
import './LinkDataPoolDialog.css'

/**
 * What the live table link is for: a new dataset; a name the script's table
 * steps (or {{data.*}} references) read but the script does not hold; or the
 * live table dataset at index, which `expected` names.
 */
export type LinkLiveTableMode =
  | { kind: 'add' }
  | { kind: 'alias'; alias: string }
  | { kind: 'change'; index: number; expected: ScriptDataSource }

type Scope = 'run' | 'project'

/** The pool select's value for a seeded table whose data pool must be chosen again. */
const UNRESOLVED_POOL = '__choose_again__'

function usageFor(script: ScriptDefinition, alias: string): DataAliasUsage | undefined {
  const key = alias.trim().toLowerCase()
  return key ? scriptDataUsage(script).find(item => item.alias.trim().toLowerCase() === key) : undefined
}

function needFor(script: ScriptDefinition, usage: DataAliasUsage | undefined): ScenarioDataNeed | undefined {
  return usage ? { ...usage, scripts: [script.name?.trim() || 'This script'] } : undefined
}

function savesRows(binding: ScenarioDataPoolBinding): boolean {
  return binding.scope !== 'project' && ['write_back', 'save_as_new'].includes(binding.live_options?.end_mode || '')
}

/** Whether the binding saves its rows where the declaration being changed already did: same end, output name and seed pool. */
function sameOutput(binding: ScenarioDataPoolBinding, mode: LinkLiveTableMode): boolean {
  if (mode.kind !== 'change') return false
  const before = mode.expected
  return (before.live_table?.end_mode || '') === (binding.live_options?.end_mode || '')
    && (before.live_table?.output_pool_name || '').trim() === (binding.live_options?.output_pool_name || '').trim()
    && (before.pool_id || '') === (binding.pool_id || '')
}

/** A run table with no data pool chosen: it starts empty with the columns the script names. */
function emptyRunTable(binding: ScenarioDataPoolBinding, script: ScriptDefinition, usage: DataAliasUsage | undefined): ScenarioDataPoolBinding {
  const next = { ...binding, pool_id: '', pool_name: undefined, ...tableChoicePatch({ ...binding, pool_id: '' }, 'run', [], needFor(script, usage)) }
  const columns = next.live_options?.columns?.length ? next.live_options.columns : [...(usage?.columns || [])]
  return { ...next, live_options: { ...next.live_options, seed_policy: 'empty', columns } }
}

function initialBinding(script: ScriptDefinition, mode: LinkLiveTableMode): ScenarioDataPoolBinding {
  if (mode.kind === 'change') return bindingFromLiveTableDataset(mode.expected)
  const alias = mode.kind === 'alias' ? mode.alias : ''
  return emptyRunTable({ alias, pool_id: '', access_mode: 'live', selection_strategy: 'manual' }, script, usageFor(script, alias))
}

export default function LinkLiveTableDialog({
  projectId,
  script,
  mode,
  manageAccess = 'denied',
  onLink,
  onClose,
}: {
  projectId: string
  script: ScriptDefinition
  mode: LinkLiveTableMode
  /** Whether the viewer may manage data pools: saving a run's rows to one needs it. */
  manageAccess?: DataPoolManageAccess
  /** Called with the live table dataset; the editor adds it to the script or swaps it in. */
  onLink: (source: ScriptDataSource) => void
  onClose: () => void
}) {
  const nameId = useId()
  const [binding, setBinding] = useState<ScenarioDataPoolBinding>(() => initialBinding(script, mode))
  const [submitted, setSubmitted] = useState(false)
  const scope: Scope = binding.scope === 'project' ? 'project' : 'run'
  const pools = useDataPools(projectId)
  const tables = useProjectLiveTables(projectId, scope === 'project')
  const fixedName = mode.kind === 'alias' || mode.kind === 'change'
  const usage = useMemo(() => usageFor(script, binding.alias), [binding.alias, script])
  // Set once the author chooses anything but the name: a later rename keeps those choices.
  const touched = useRef(false)
  const project = scope === 'project' ? tables.tables.find(item => item.id === binding.project_table_id) : undefined
  const problems = [
    ...liveTableDatasetProblems(script, binding, { editingIndex: mode.kind === 'change' ? mode.index : undefined }),
    ...(scope === 'project' && binding.project_table_id && !project && !tables.loading && !tables.error
      ? [{ field: 'project_table' as const, message: 'Choose an available project live table.' }] : []),
    ...(scope === 'run' && binding.pool_id && !pools.loading && !pools.error && !pools.activePools.some(pool => pool.id === binding.pool_id)
      ? [{ field: 'pool' as const, message: 'Choose an available data pool, or start the table empty.' }] : []),
    ...(manageAccess !== 'allowed' && savesRows(binding) && !sameOutput(binding, mode)
      ? [{ field: 'end_mode' as const, message: 'Only someone who can manage data pools can change where this table saves its rows. Choose Discard runtime changes, or keep the saved choice.' }] : []),
    ...(project?.profile === 'vts_columns' && binding.selection_strategy === 'lease'
      ? [{ field: 'selection_strategy' as const, message: 'A shared-columns table cannot lease rows. Choose another way to take a row each iteration.' }] : []),
  ]
  const invalidFields = new Set(problems.map(problem => problem.field).filter(field => field !== 'name' && field !== 'limits')) as ReadonlySet<Exclude<(typeof problems)[number]['field'], 'name' | 'limits'>>
  const nameProblem = problems.find(problem => problem.field === 'name')?.message || ''
  const patch = (next: Partial<ScenarioDataPoolBinding>) => setBinding(current => {
    touched.current = true
    let merged = { ...current, ...next }
    // Lease limits go with leasing: their fields are hidden once it is off.
    if (merged.selection_strategy !== 'lease' && (merged.live_options?.lease_ttl_ms !== undefined || merged.live_options?.max_delivery_attempts !== undefined)) {
      const options = { ...merged.live_options }
      delete options.lease_ttl_ms
      delete options.max_delivery_attempts
      merged = { ...merged, live_options: options }
    }
    // An empty table has no data pool: the pool choice goes with it.
    return merged.scope !== 'project' && merged.live_options?.seed_policy === 'empty' && merged.pool_id ? { ...merged, pool_id: '', pool_name: undefined } : merged
  })
  const poolColumns = pools.activePools.find(item => item.id === binding.pool_id)?.columns || []
  // What the script's steps need that this table cannot give: warnings, not blockers.
  const mismatches = dataBindingMismatches(binding, needFor(script, usage), { columns: bindingColumns(binding, poolColumns, project?.columns), kind: project?.profile })

  const renameTo = (alias: string) => {
    // A name the script already uses brings that use's defaults, while nothing else is chosen yet.
    const next = usageFor(script, alias)
    setBinding(current => {
      if (!next || scope !== 'run' || current.pool_id) return { ...current, alias }
      if (!touched.current) return { ...emptyRunTable(current, script, next), alias }
      // Chosen settings stay; an empty table that declares no columns yet takes the script's.
      const options = current.live_options || {}
      return options.seed_policy === 'empty' && !options.columns?.length ? { ...current, alias, live_options: { ...options, columns: [...next.columns] } } : { ...current, alias }
    })
  }
  const chooseScope = (next: Scope) => {
    if (next === scope) return
    touched.current = true
    // The other scope's choices go: a project table owns its schema and lifecycle.
    setBinding(current => next === 'run'
      ? emptyRunTable(current, script, usage)
      : { ...current, pool_id: '', pool_name: undefined, ...tableChoicePatch({ ...current, pool_id: '' }, next, [], needFor(script, usage)) })
  }
  const choosePool = (poolId: string) => {
    const pool = pools.activePools.find(item => item.id === poolId)
    const options = binding.live_options || {}
    patch({
      pool_id: poolId, pool_name: pool?.name,
      // No data pool: the table starts empty, and nothing can be written back.
      live_options: {
        ...options,
        seed_policy: poolId ? 'current_at_start' : 'empty',
        ...(!poolId && options.end_mode === 'write_back' ? { end_mode: 'discard' as const } : {}),
        // A seeded table takes the pool's columns when the run starts, so none are
        // declared (Debug replays need the declared ones and cap them at 32). An
        // empty table declares the columns the script uses.
        columns: poolId ? [] : options.columns?.length ? options.columns : [...(usage?.columns || [])],
      },
    })
  }

  const submit = () => {
    setSubmitted(true)
    if (problems.length > 0) return
    const table = tables.tables.find(item => item.id === binding.project_table_id)
    const pool = pools.pools.find(item => item.id === binding.pool_id)
    // While the list loads, or when the viewer cannot see the table, keep the saved name of an unchanged choice.
    const saved = mode.kind === 'change' && mode.expected.live_table?.project_table_id === binding.project_table_id ? mode.expected.live_table?.project_table_name : undefined
    onLink(liveTableDatasetFromBinding(binding, { poolName: pool?.name, projectTableName: table?.name || saved }))
  }

  const title = mode.kind === 'change' ? `Change the live table of ${binding.alias}` : 'Link a live table'
  return (
    <ModalDialog
      open
      title={title}
      headerTag="h3"
      size="md"
      className="link-data-pool-dialog"
      bodyClassName="link-data-pool-form"
      onClose={onClose}
      // The problem list below covers every limit, including fields inside a collapsed section.
      noValidate
      onSubmit={event => { event.preventDefault(); submit() }}
      footer={(
        <>
          <button type="button" className="btn btn-ghost" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn btn-primary">{mode.kind === 'change' ? 'Save' : 'Link live table'}</button>
        </>
      )}
    >
      <p>A live table lets every VUser of a run share rows the script reads, takes, leases or adds. Runs provision it; Debug replays an isolated copy.</p>
      <label htmlFor={nameId}><span>Data name</span></label>
      <input
        id={nameId}
        value={binding.alias}
        readOnly={fixedName}
        aria-invalid={submitted && nameProblem ? true : undefined}
        aria-describedby={submitted && nameProblem ? `${nameId}-problem` : undefined}
        autoComplete="off"
        onChange={event => mode.kind === 'add' ? renameTo(event.target.value) : patch({ alias: event.target.value })}
      />
      {submitted && nameProblem && <p id={`${nameId}-problem`} role="alert">{nameProblem}</p>}
      <fieldset className="link-live-table-scope">
        <legend>Table</legend>
        <label className="link-data-pool-option"><input type="radio" name={`${nameId}-scope`} checked={scope === 'run'} onChange={() => chooseScope('run')} /> <span>Live table for this run</span></label>
        <label className="link-data-pool-option"><input type="radio" name={`${nameId}-scope`} checked={scope === 'project'} onChange={() => chooseScope('project')} /> <span>Project live table</span></label>
      </fieldset>
      {scope === 'run' ? (
        <>
          <label>
            <span>Starting data pool (optional)</span>
            <select value={binding.pool_id || (binding.live_options?.seed_policy === 'empty' ? '' : UNRESOLVED_POOL)} disabled={pools.loading} aria-invalid={submitted && problems.some(problem => problem.field === 'pool') ? true : undefined} onChange={event => choosePool(event.target.value)}>
              <option value="">No data pool: start empty</option>
              {!binding.pool_id && binding.live_options?.seed_policy !== 'empty' && <option value={UNRESOLVED_POOL} disabled>{binding.pool_name || 'A data pool'} — choose again</option>}
              {binding.pool_id && !pools.activePools.some(pool => pool.id === binding.pool_id) && <option value={binding.pool_id}>{binding.pool_name || 'Unavailable data pool'} — choose again</option>}
              {pools.activePools.map(pool => <option key={pool.id} value={pool.id}>{pool.name}</option>)}
            </select>
          </label>
          {pools.error && <p role="alert">{pools.error}</p>}
          <LiveTableBindingOptions
            binding={binding}
            canManage={manageAccess === 'allowed'}
            knownColumns={usage?.columns || []}
            invalidFields={submitted ? invalidFields : undefined}
            noPriorRunSeed
            intro="Each run gets its own table, shared by every group and load generator of that run."
            onChange={patch}
          />
        </>
      ) : (
        <ProjectLiveTableBinding projectId={projectId} binding={binding} tablesState={tables} invalidFields={submitted ? invalidFields : undefined} onChange={patch} />
      )}
      {mismatches.length > 0 && (
        <ul className="link-data-pool-problems" aria-label="Warnings">
          {mismatches.map(message => <li key={message}>{message}</li>)}
        </ul>
      )}
      {submitted && problems.filter(problem => problem.field !== 'name').length > 0 && (
        <ul role="alert" className="link-data-pool-problems">
          {problems.filter(problem => problem.field !== 'name').map(problem => <li key={problem.message}>{problem.message}</li>)}
        </ul>
      )}
    </ModalDialog>
  )
}
