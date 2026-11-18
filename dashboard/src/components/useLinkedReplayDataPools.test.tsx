// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ReplayPreflight, ScriptDefinition } from '../types/scripts'
import type { LinkedReplayPools } from './linkedDataPoolReplay'
import { clearLinkedDataPoolReads, linkedReplayPoolOf, nextLinkedDataPoolRefresh, useLinkedDataPool, useLinkedReplayDataPools, useScriptReplayDataPools, type LinkedDataPoolLookup } from './useLinkedDataPool'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const getDataPoolMock = vi.fn()

vi.mock('../hooks/useApi', () => ({
  useApi: () => ({ getDataPool: getDataPoolMock }),
}))

vi.mock('../hooks/api/useScriptApi', () => ({
  useScriptApi: () => ({ getDataPool: getDataPoolMock }),
}))

let latest: LinkedReplayPools | undefined
function Probe({ ids, refresh }: { ids: string[]; refresh: number }) {
  latest = useLinkedReplayDataPools('project-1', ids, refresh)
  return null
}

describe('useLinkedReplayDataPools', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    latest = undefined
    getDataPoolMock.mockReset()
    clearLinkedDataPoolReads()
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('reads each linked data pool with its run columns active row count, and reads again on a refresh', async () => {
    let archived = true
    getDataPoolMock.mockImplementation(async (id: string) => {
      if (id === 'pool-gone') throw Object.assign(new Error('not found'), { status: 404 })
      if (id === 'pool-flaky') throw new Error('network down')
      if (id === 'pool-other') return { data_pool: { id, name: 'Elsewhere', project_id: 'project-2' }, rows: [], run_columns: { columns: [], row_columns: [], empty_columns: [], active_rows: 4, scanned_rows: 4, complete: true } }
      // Nine stored rows, every one consumed: a run reads none.
      return { data_pool: { id, name: 'Customers', project_id: 'project-1', ...(archived ? { archived_at: '2026-11-01T00:00:00Z' } : {}) }, rows: [], total: 9, run_columns: { columns: ['email'], row_columns: ['email'], empty_columns: [], active_rows: 0, scanned_rows: 9, complete: true } }
    })
    const ids = ['pool-flaky', 'pool-gone', 'pool-here', 'pool-other']
    await act(async () => root.render(<Probe ids={ids} refresh={0} />))
    await act(async () => { await Promise.resolve() })
    expect(getDataPoolMock).toHaveBeenCalledWith('pool-here', expect.objectContaining({ runColumns: true }))
    expect(latest?.get('pool-here')).toEqual({ name: 'Customers', archived: true, activeRows: 0 })
    expect(latest?.get('pool-gone')).toBeNull()
    expect(latest?.get('pool-other')).toBeNull()
    expect(latest?.has('pool-flaky')).toBe(false)

    // Restored in Test data: the next read, on a refresh, no longer refuses it.
    archived = false
    await act(async () => root.render(<Probe ids={ids} refresh={nextLinkedDataPoolRefresh()} />))
    await act(async () => { await Promise.resolve() })
    expect(latest?.get('pool-here')).toEqual({ name: 'Customers', archived: false, activeRows: 0 })
    expect(getDataPoolMock).toHaveBeenCalledTimes(8)
  })

  it('leaves the count unknown when the scan stopped before every row, even when it found none active', () => {
    const pool = { id: 'p', name: 'Big', project_id: 'project-1', created_at: '', updated_at: '' }
    const facts = (active: number, complete: boolean) => ({ columns: [], row_columns: [], empty_columns: [], active_rows: active, scanned_rows: 50000, complete })
    expect(linkedReplayPoolOf({ data_pool: pool, run_columns: facts(1204, true) }, 'project-1')).toEqual({ name: 'Big', archived: false, activeRows: 1204 })
    expect(linkedReplayPoolOf({ data_pool: pool, run_columns: facts(50000, false) }, 'project-1')?.activeRows).toBeNull()
    // Active rows may lie past the rows scanned; the replay reads on to them.
    expect(linkedReplayPoolOf({ data_pool: pool, run_columns: facts(0, false) }, 'project-1')?.activeRows).toBeNull()
    expect(linkedReplayPoolOf({ data_pool: pool, run_columns: facts(0, true) }, 'project-1')?.activeRows).toBe(0)
    expect(linkedReplayPoolOf({ data_pool: pool }, 'project-1')?.activeRows).toBeNull()
  })

  describe('the script editor\'s reads', () => {
    const script: Pick<ScriptDefinition, 'data_sources' | 'project_id'> = {
      project_id: 'project-1',
      data_sources: [{ name: 'customers', type: 'data_pool', pool_id: 'pool-here', pool_name: 'Customers', strategy: 'sequential', first_row_header: false }],
    }
    const runColumns = (active: number) => ({ columns: ['email'], row_columns: active > 0 ? ['email'] : [], empty_columns: active > 0 ? [] : ['email'], active_rows: active, scanned_rows: 3, complete: true })
    let replay: ReturnType<typeof useScriptReplayDataPools>
    let view: LinkedDataPoolLookup
    // The editor: its replay reads, and the linked dataset view under the editor's own refresh key.
    function Editor({ readinessOpen, editorRefresh, validation = null, sessionId = '' }: { readinessOpen: boolean; editorRefresh: number; validation?: ReplayPreflight | null; sessionId?: string }) {
      replay = useScriptReplayDataPools(script, 'project-1', readinessOpen, editorRefresh, validation, sessionId)
      view = useLinkedDataPool('project-1', 'pool-here', editorRefresh)
      return null
    }
    const settle = async () => { for (let turn = 0; turn < 3; turn++) await act(async () => { await Promise.resolve() }) }
    const show = async (props: Parameters<typeof Editor>[0]) => {
      await act(async () => root.render(<Editor {...props} />))
      await settle()
    }
    const preflight = (checks: ReplayPreflight['checks'], patch: Partial<ReplayPreflight> = {}): ReplayPreflight => ({ valid: true, action_count: 1, expected_action_count: 1, data_source_count: 1, parameter_count: 0, checks, ...patch })
    const linkedCheck = (shown: ReplayPreflight) => shown.checks?.find(check => check.id === 'linked-data-pool:customers')

    it('reads again when Test data closes, even right after Checks & readiness asked for its own read', async () => {
      let active = 0
      let archived = false
      getDataPoolMock.mockImplementation(async (id: string) => ({ data_pool: { id, name: 'Customers', project_id: 'project-1', columns: ['email'], ...(archived ? { archived_at: '2026-11-01T00:00:00Z' } : {}) }, rows: [], total: 3, run_columns: runColumns(active) }))
      await show({ readinessOpen: false, editorRefresh: 0 })
      expect(getDataPoolMock).toHaveBeenCalledTimes(1)
      // Checks & readiness opens: the first refresh the replay reads ask for.
      await show({ readinessOpen: true, editorRefresh: 0 })
      expect(getDataPoolMock).toHaveBeenCalledTimes(2)
      expect(replay.pools?.get('pool-here')).toEqual({ name: 'Customers', archived: false, activeRows: 0 })
      expect(view.facts?.active_rows).toBe(0)

      // A row is enabled in Test data, which closes moments later: the first
      // refresh the editor asks for. Counted on their own, both refreshes
      // were "1", and the read made for Checks & readiness answered this one.
      active = 1
      await show({ readinessOpen: true, editorRefresh: nextLinkedDataPoolRefresh() })
      expect(getDataPoolMock).toHaveBeenCalledTimes(3)
      expect(view.facts?.active_rows).toBe(1)
      // The replay reads follow the editor's refresh too, on the same request.
      expect(replay.pools?.get('pool-here')).toEqual({ name: 'Customers', archived: false, activeRows: 1 })

      // And the other way round: a Recheck right after is never answered by the read Test data's close made.
      archived = true
      await act(async () => replay.refresh())
      await settle()
      expect(getDataPoolMock).toHaveBeenCalledTimes(4)
      expect(replay.pools?.get('pool-here')).toEqual({ name: 'Customers', archived: true, activeRows: 1 })
    })

    it('never answers a refresh with a read that started before it, in flight or finished', async () => {
      const answers: Array<(active: number) => void> = []
      getDataPoolMock.mockImplementation((id: string) => new Promise(resolve => {
        answers.push(active => resolve({ data_pool: { id, name: 'Customers', project_id: 'project-1', columns: ['email'] }, rows: [], total: 3, run_columns: runColumns(active) }))
      }))
      await show({ readinessOpen: false, editorRefresh: 0 })
      expect(answers).toHaveLength(1)
      // Still in flight when Test data closes: the older read is not shared.
      await show({ readinessOpen: false, editorRefresh: nextLinkedDataPoolRefresh() })
      expect(answers).toHaveLength(2)
      await act(async () => answers[1](2))
      await settle()
      expect(view.facts?.active_rows).toBe(2)
      // The older read answers last and replaces nothing, here or in the reads kept for reuse.
      await act(async () => answers[0](0))
      await settle()
      expect(view.facts?.active_rows).toBe(2)
      await act(async () => root.unmount())
      root = createRoot(container)
      await show({ readinessOpen: false, editorRefresh: 0 })
      expect(answers).toHaveLength(2)
      expect(view.facts?.active_rows).toBe(2)
    })

    it('lets the editor\'s newer read replace a stored validation\'s verdict on a linked data pool, and not an older or same-time one', async () => {
      let archived = true
      getDataPoolMock.mockImplementation(async (id: string) => ({ data_pool: { id, name: 'Customers', project_id: 'project-1', columns: ['email'], ...(archived ? { archived_at: '2026-11-01T00:00:00Z' } : {}) }, rows: [], total: 3, run_columns: runColumns(3) }))
      const refusal = 'data source "customers" links the data pool "Customers", which is archived'
      const refused = preflight([
        { id: 'data_sources', label: 'Data source readiness', status: 'fail', detail: refusal },
        { id: 'linked-data-pool:customers', label: 'Data pool for "customers"', status: 'fail', detail: refusal },
      ], { valid: false, issues: [refusal], data_source_issues: [refusal] })
      await show({ readinessOpen: true, editorRefresh: 0 })
      // A Recheck: the editor reads the data pools again and the validation answers.
      await act(async () => replay.refresh())
      await settle()
      await show({ readinessOpen: true, editorRefresh: 0, validation: refused })
      // Read at the same time as the validation: the controller's verdict stands.
      expect(replay.withChecks(refused, 'validation')).toBe(refused)

      // Restored in Test data, which closes: the editor's newer read stands until the next Recheck.
      archived = false
      await show({ readinessOpen: true, editorRefresh: nextLinkedDataPoolRefresh(), validation: refused })
      const shown = replay.withChecks(refused, 'validation')
      expect(linkedCheck(shown)).toMatchObject({ status: 'pass', detail: 'Data pool Customers, 3 rows, first row for a single iteration.' })
      expect(shown).toMatchObject({ valid: true, issues: [], data_source_issues: [] })
      expect(shown.checks?.find(check => check.id === 'data_sources')).toMatchObject({ status: 'warn', detail: '1 data source ready' })
      // A preflight that is not a stored one (the editor's own, a refused start's) is left as it is.
      expect(replay.withChecks(refused)).toBe(refused)

      // The next Recheck answers after that read: its verdict stands again.
      const passed = preflight([{ id: 'linked-data-pool:customers', label: 'Data pool for "customers"', status: 'pass', detail: 'Replay reads the first active rows.' }])
      await act(async () => replay.refresh())
      await settle()
      await show({ readinessOpen: true, editorRefresh: 0, validation: passed })
      expect(linkedCheck(replay.withChecks(passed, 'validation'))?.detail).toBe('Data pool Customers, 3 rows, first row for a single iteration. Replay reads the first active rows.')

      // Archived since, and Checks & readiness opens again: the stale pass does not stand either.
      archived = true
      await show({ readinessOpen: false, editorRefresh: 0, validation: passed })
      await show({ readinessOpen: true, editorRefresh: 0, validation: passed })
      const stale = replay.withChecks(passed, 'validation')
      expect(linkedCheck(stale)).toMatchObject({ status: 'fail', detail: 'Data source customers links the data pool Customers, which is archived.' })
      expect(stale.valid).toBe(false)

      // A run's preflight is judged by when its session started, not by the validation's time.
      const ran = preflight([{ id: 'linked-data-pool:customers', label: 'Data pool for "customers"', status: 'pass', detail: 'Replay reads all 3 rows of the data pool "Customers".' }])
      await show({ readinessOpen: true, editorRefresh: 0, validation: passed, sessionId: 'session-1' })
      expect(linkedCheck(replay.withChecks(ran, 'session'))?.status).toBe('pass')
      await show({ readinessOpen: true, editorRefresh: nextLinkedDataPoolRefresh(), validation: passed, sessionId: 'session-1' })
      expect(linkedCheck(replay.withChecks(ran, 'session'))).toMatchObject({ status: 'fail', detail: 'Data source customers links the data pool Customers, which is archived.' })
    })
  })

  it('reads nothing for a script with no links', async () => {
    await act(async () => root.render(<Probe ids={[]} refresh={0} />))
    expect(latest).toBeUndefined()
    expect(getDataPoolMock).not.toHaveBeenCalled()
  })
})
