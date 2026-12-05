import { describe, expect, it } from 'vitest'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { isLiveTableDataset, isProjectLiveTableDataset, liveTableDatasetSubtitle } from './liveTableDatasetLabels'
import { bindingFromLiveTableDataset, liveTableDatasetFromBinding, liveTableDatasetProblems } from './scriptLiveTableModel'

const script = (sources: ScriptDataSource[] = []): ScriptDefinition => ({ name: 'S', version: '1', protocol: 'http', actions: [], data_sources: sources } as unknown as ScriptDefinition)

describe('scriptLiveTableModel', () => {
  it('round-trips a run table seeded from a data pool without writing defaults', () => {
    const source: ScriptDataSource = { name: 'work', type: 'live_table', strategy: '', first_row_header: false, pool_id: 'p1', pool_name: 'Work', columns: ['id'], live_table: { selection: 'lease', end_mode: 'write_back' } }
    const binding = bindingFromLiveTableDataset(source)
    expect(binding).toMatchObject({ alias: 'work', access_mode: 'live', scope: 'run', pool_id: 'p1', selection_strategy: 'lease' })
    // Unset options are absent, not undefined: the editors spread their defaults under them.
    expect(binding.live_options).toStrictEqual({ columns: ['id'], end_mode: 'write_back' })
    const back = liveTableDatasetFromBinding(binding)
    expect(back).toEqual(source)
  })

  it('round-trips an empty run table and a project table', () => {
    const empty: ScriptDataSource = { name: 'scratch', type: 'live_table', strategy: '', first_row_header: false, columns: ['id', 'state'], live_table: { seed_policy: 'empty' } }
    expect(liveTableDatasetFromBinding(bindingFromLiveTableDataset(empty))).toEqual(empty)
    const project: ScriptDataSource = { name: 'orders', type: 'live_table', strategy: '', first_row_header: false, live_table: { scope: 'project', project_table_id: 't1', project_table_name: 'Orders', selection: 'next' } }
    const binding = bindingFromLiveTableDataset(project)
    expect(binding).toMatchObject({ scope: 'project', project_table_id: 't1', pool_id: '' })
    expect(liveTableDatasetFromBinding(binding, { projectTableName: 'Orders' })).toEqual(project)
  })

  it('omits options left at their defaults', () => {
    const source = liveTableDatasetFromBinding({ alias: 'work', access_mode: 'live', scope: 'run', pool_id: 'p1', selection_strategy: 'manual', live_options: { profile: 'native_queue', seed_policy: 'current_at_start', durability: 'memory', end_mode: 'discard', empty_policy: 'error' } }, { poolName: 'Work' })
    expect(source.live_table).toEqual({})
    expect(source.pool_name).toBe('Work')
    // The controller's default timeouts are not written either.
    const project = liveTableDatasetFromBinding({ alias: 'q', access_mode: 'live', scope: 'project', pool_id: '', project_table_id: 't1', selection_strategy: 'manual', live_options: { empty_policy: 'error', operation_timeout_ms: 120000 } })
    expect(project.live_table).toEqual({ scope: 'project', project_table_id: 't1' })
    const memory = liveTableDatasetFromBinding({ alias: 'q', access_mode: 'live', scope: 'run', pool_id: 'p', selection_strategy: 'manual', live_options: { empty_policy: 'wait', wait_ms: 5000, operation_timeout_ms: 10000 } })
    expect(memory.live_table).toEqual({ empty_policy: 'wait', wait_ms: 5000 })
  })

  it('lists problems without the binding prefix', () => {
    const base = { alias: 'work', access_mode: 'live' as const, scope: 'run' as const, pool_id: '', selection_strategy: 'manual' as const }
    const problems = liveTableDatasetProblems(script([{ name: 'Work', type: 'csv', strategy: '', first_row_header: true }]), { ...base, live_options: { seed_policy: 'empty' } })
    expect(problems.map(problem => problem.message)).toEqual(['The script already has a dataset named work.', 'An empty live table requires declared columns.'])
    // An invalid name is reported once, as the name problem.
    expect(liveTableDatasetProblems(script(), { ...base, alias: '1abc', pool_id: 'p' }).map(problem => problem.field)).toEqual(['name'])
    // The controller's upper limits are checked before save.
    expect(liveTableDatasetProblems(script(), { ...base, pool_id: 'p', live_options: { max_rows: 200000, operation_timeout_ms: 130000 } }).map(problem => problem.message))
      .toEqual(['Operation timeout must be between 1 and 120000.', 'Maximum rows must be between 1 and 100000.'])
    // Cross-field rules the controller applies after its defaults.
    expect(liveTableDatasetProblems(script(), { ...base, pool_id: 'p', live_options: { max_lease_lifetime_ms: 5000 } }).map(problem => problem.message))
      .toEqual(['Maximum lease lifetime must be at least the lease time (30000 ms).'])
    expect(liveTableDatasetProblems(script(), { ...base, pool_id: 'p', live_options: { durability: 'durable', retry_window_ms: 60000 } }).map(problem => problem.message))
      .toEqual(['Retry window must be at least 135000 ms to cover the operation timeout.'])
    expect(liveTableDatasetProblems(script(), { ...base, pool_id: 'p', live_options: { operation_timeout_ms: -5 } }).map(problem => problem.field)).toContain('operation_timeout_ms')
    const many = Array.from({ length: 16 }, (_, index) => ({ name: `t${index}`, type: 'live_table', strategy: '', first_row_header: false }))
    expect(liveTableDatasetProblems(script(many), { ...base, pool_id: 'p' }).map(problem => problem.message)).toContain('A script can declare at most 16 live tables.')
    expect(liveTableDatasetProblems(script(), { ...base, pool_id: 'p', live_options: { seed_policy: 'original_seed' } }).map(problem => problem.field)).toContain('seed_run_id')
    expect(liveTableDatasetProblems(script([{ name: 'work', type: 'live_table', strategy: '', first_row_header: false }]), { ...base, pool_id: 'p' }, { editingIndex: 0 })).toEqual([])
  })
})

describe('liveTableDatasetLabels', () => {
  it('recognizes live table datasets and says where their rows come from', () => {
    const run: ScriptDataSource = { name: 'work', type: ' Live_Table ', strategy: '', first_row_header: false, pool_id: 'p1', pool_name: 'Jobs', live_table: { end_mode: 'save_as_new' } }
    expect(isLiveTableDataset(run)).toBe(true)
    expect(liveTableDatasetSubtitle(run)).toBe('Live table for each run, seeded from Jobs, saved as a new data pool when the run ends')
    const project: ScriptDataSource = { name: 'orders', type: 'live_table', strategy: '', first_row_header: false, live_table: { scope: 'project' } }
    expect(isProjectLiveTableDataset(project)).toBe(true)
    expect(liveTableDatasetSubtitle(project)).toBe('Project live table, not chosen yet')
    // The id decides whether a choice was made; the name is only a hint.
    expect(liveTableDatasetSubtitle({ ...project, live_table: { scope: 'project', project_table_id: 't1' } })).toBe('Project live table')
    expect(liveTableDatasetSubtitle({ ...project, live_table: { scope: 'project', project_table_name: 'Orders' } })).toBe('Project live table Orders, to choose again')
    expect(liveTableDatasetSubtitle({ ...run, pool_id: '' })).toBe('Live table for each run, seed data pool Jobs to choose again, saved as a new data pool when the run ends')
    expect(liveTableDatasetSubtitle({ ...run, pool_id: '', pool_name: '' })).toBe('Live table for each run, seed data pool not chosen yet, saved as a new data pool when the run ends')
  })
})
