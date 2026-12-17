// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import type { SharedDataPoolRow } from '../types/dataPools'
import type { SharedAssetDataPoolScriptUse } from '../types/sharedAssets'
import { useDataPoolEditSession, type DataPoolEditSession } from './useDataPoolEditSession'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('useDataPoolEditSession', () => {
  let container: HTMLDivElement
  let root: Root
  let session: DataPoolEditSession

  const serverRows: SharedDataPoolRow[] = [
    { id: 'r1', pool_id: 'pool-1', data: { customer_id: 'C-1', tier: 'gold' }, status: 'active', version: 1, created_at: '', updated_at: '' },
    { id: 'r2', pool_id: 'pool-1', data: { customer_id: 'C-2', tier: 'silver' }, status: 'active', version: 1, created_at: '', updated_at: '' },
  ]
  const scriptUses: SharedAssetDataPoolScriptUse[] = [
    { id: 's1', name: 'Checkout', dataset: 'customers', read_columns: ['customer_id', 'tier'] },
  ]

  function Harness({ poolId = 'pool-1' }: { poolId?: string }) {
    session = useDataPoolEditSession({
      poolId,
      poolName: 'Customers',
      declaredColumns: ['customer_id', 'tier'],
      serverRows,
      serverTotal: serverRows.length,
      rowsHasMore: false,
      hasActiveServerFilter: false,
      scriptUses,
      canManage: true,
    })
    return null
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('tracks staged cell edits, clears cells to unset, adds blank/footer rows, bulk deletes, undoes/redoes, and detects breaking script impact', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <Harness />
        </NavigationGuardProvider>,
      )
    })

    expect(session.isDirty).toBe(false)
    expect(session.canUndo).toBe(false)
    expect(session.canRedo).toBe(false)
    expect(session.clientScriptImpact.breaking).toBe(false)

    // Edit a cell and undo/redo it.
    await act(async () => {
      session.setCell('r1', 'tier', 'platinum')
    })
    expect(session.isDirty).toBe(true)
    expect(session.canUndo).toBe(true)
    expect(session.displayRows[0].values.tier).toBe('platinum')
    expect(session.displayRows[0].status).toBe('Edited')

    // Clear a cell to unset (removes key from data).
    await act(async () => {
      session.setCell('r1', 'tier', null)
    })
    expect(Object.prototype.hasOwnProperty.call(session.displayRows[0].values, 'tier')).toBe(false)

    await act(async () => session.undo())
    expect(session.displayRows[0].values.tier).toBe('platinum')

    await act(async () => session.redo())
    expect(Object.prototype.hasOwnProperty.call(session.displayRows[0].values, 'tier')).toBe(false)

    // Add a blank row at the top and a footer row at the bottom.
    await act(async () => {
      session.addBlankRow()
      session.addRows([{ customer_id: 'C-3', tier: 'bronze' }], 'bottom')
    })
    expect(session.displayRows).toHaveLength(4)
    expect(session.displayRows[0].status).toBe('New')
    expect(session.displayRows[0].values).toEqual({})
    expect(session.displayRows[3].values).toEqual({ customer_id: 'C-3', tier: 'bronze' })
    expect(session.effectiveTotalRows).toBe(4)

    // Bulk delete one persisted row and the blank staged row in one undo step.
    const blankId = session.displayRows[0].id
    await act(async () => {
      session.deleteRows([blankId, 'r2'])
    })
    expect(session.displayRows.map(r => r.id)).toEqual(['r1', expect.stringMatching(/^staged-/)])
    expect(session.effectiveTotalRows).toBe(2)

    // Removing a script-read column triggers breaking client impact.
    await act(async () => {
      session.removeColumn('tier')
    })
    expect(session.clientScriptImpact.breaking).toBe(true)
    expect(session.clientScriptImpact.affected_scripts[0].missing_columns).toEqual(['tier'])

    const payload = session.buildCommitRequest({ mode: 'replace' })
    expect(payload).toMatchObject({
      mode: 'replace',
      has_columns: true,
      columns: ['customer_id'],
      removed_columns: ['tier'],
      deleted_row_ids: ['r2'],
      added_rows: [{ customer_id: 'C-3' }],
    })
    expect(payload.updated_rows?.r1).toEqual({ customer_id: 'C-1' })

    // Undo removing the column restores it and clears breaking missing_columns.
    await act(async () => session.undo())
    expect(session.displayColumns).toEqual(['customer_id', 'tier'])
    expect(session.clientScriptImpact.breaking).toBe(false)

    // Discard resets all staged work.
    await act(async () => session.discard())
    expect(session.isDirty).toBe(false)
    expect(session.displayRows).toHaveLength(2)
  })

  it('treats "available" and custom active statuses as active and adjusts filtered effectiveTotalRows', async () => {
    const customRows: SharedDataPoolRow[] = [
      { id: 'r1', pool_id: 'p2', data: { customer_id: 'C-1', tier: 'gold' }, version: 1, status: 'available', created_at: '', updated_at: '' },
      { id: 'r2', pool_id: 'p2', data: { customer_id: 'C-2', tier: 'silver' }, version: 1, status: 'consumed', created_at: '', updated_at: '' },
    ]
    function CustomHarness() {
      session = useDataPoolEditSession({
        poolId: 'p2',
        poolName: 'Live copy',
        declaredColumns: ['customer_id', 'tier'],
        serverRows: customRows,
        serverTotal: 50,
        rowsHasMore: false,
        hasActiveServerFilter: true,
        searchQuery: 'gold',
        scriptUses: [{ id: 's1', name: 'Script A', dataset: 'cust', read_columns: ['customer_id', 'tier'] }],
        canManage: true,
      })
      return null
    }
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <CustomHarness />
        </NavigationGuardProvider>,
      )
    })

    expect(session.clientScriptImpact.has_no_active_rows).toBe(false)
    expect(session.clientScriptImpact.breaking).toBe(false)
    await act(async () => {
      session.addRows([{ customer_id: 'C-3', tier: 'bronze' }], 'bottom')
      session.addRows([{ customer_id: 'C-4', tier: 'gold' }], 'bottom')
      session.setCell('r1', 'tier', 'bronze')
    })
    // 50 - 1 (edited r1 no longer matches "gold") + 1 (added C-4 matching "gold"; C-3 excluded) = 50.
    expect(session.effectiveTotalRows).toBe(50)
  })

  it('uses unfiltered total so a 0-match server filter is not misclassified as emptying the dataset', async () => {
    function ZeroMatchHarness() {
      session = useDataPoolEditSession({
        poolId: 'p2',
        poolName: 'Live copy',
        declaredColumns: ['email'],
        serverRows: [],
        serverTotal: 0,
        unfilteredTotal: 50,
        rowsHasMore: false,
        hasActiveServerFilter: true,
        searchQuery: 'no-such-match',
        scriptUses: [{ id: 's1', name: 'Checkout', dataset: 'accts', read_columns: ['email'] }],
        canManage: true,
      })
      return null
    }
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ZeroMatchHarness />
        </NavigationGuardProvider>,
      )
    })

    expect(session.clientScriptImpact.has_no_active_rows).toBe(false)
    expect(session.clientScriptImpact.breaking).toBe(false)
  })
})
