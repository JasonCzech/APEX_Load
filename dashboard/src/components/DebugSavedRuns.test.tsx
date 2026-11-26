// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDebugSavedRunHeader } from '../types/replay'
import DebugSavedRuns from './DebugSavedRuns'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function makeSavedHeader(overrides: Partial<ScriptDebugSavedRunHeader> = {}): ScriptDebugSavedRunHeader {
  return {
    id: 'run-1',
    project_id: 'project-1',
    script_id: 'script-1',
    source_session_id: 'sess-1',
    name: 'Checkout baseline',
    note: 'Verified payment response',
    mode: 'script_debug',
    outcome: 'passed',
    protocol: 'http',
    script_content_revision: 'scr-v1-abc',
    script_content_hash: 'sha256:abc',
    vusers: 1,
    stop_mode: '',
    iterations: 1,
    duration_ms: 820,
    started_at: '2026-06-01T10:00:00Z',
    completed_at: '2026-06-01T10:00:00.82Z',
    header: {
      outcome: 'passed',
      protocol: 'http',
      iterations: 1,
      passed_actions: 4,
      failed_actions: 0,
      elapsed_ms: 820,
      started_at: '2026-06-01T10:00:00Z',
      completed_at: '2026-06-01T10:00:00.82Z',
      evidence_trimmed: false,
    },
    evidence_bytes: 2048,
    created_by: 'editor@example.test',
    created_at: '2026-06-01T10:01:00Z',
    expires_at: '2099-08-30T10:01:00Z',
    ...overrides,
  }
}

describe('DebugSavedRuns', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('renders a sortable master-detail catalog with badges, direct export, open, and confirmed delete for editors', async () => {
    const first = makeSavedHeader({
      id: 'run-new',
      name: 'Checkout retry',
      outcome: 'failed',
      created_at: '2026-06-02T10:01:00Z',
      script_content_revision: 'scr-v2-current',
      duration_ms: 950,
      header: {
        outcome: 'failed',
        protocol: 'http',
        iterations: 1,
        passed_actions: 2,
        failed_actions: 1,
        elapsed_ms: 950,
        started_at: '2026-06-02T10:00:00Z',
        completed_at: '2026-06-02T10:00:00.95Z',
        evidence_trimmed: true,
        trimmed_counts: { screenshots: 1 },
      },
    })
    const second = makeSavedHeader({
      id: 'run-multi',
      name: 'Load smoke',
      mode: 'concurrency',
      vusers: 20,
      outcome: 'stopped',
      duration_ms: 4200,
      created_at: '2026-06-01T10:01:00Z',
      script_content_revision: 'scr-v1-old',
      note: 'Captured under 20 VUsers',
      header: {
        outcome: 'stopped',
        protocol: 'http',
        vusers: 20,
        stop_mode: 'duration',
        iterations: 100,
        error_rate: 0.05,
        elapsed_ms: 4200,
        started_at: '2026-06-01T10:00:00Z',
        completed_at: '2026-06-01T10:00:04.2Z',
        evidence_trimmed: false,
      },
    })

    const onOpenRun = vi.fn().mockResolvedValue(undefined)
    const onExportRun = vi.fn().mockResolvedValue(undefined)
    const onDeleteRun = vi.fn().mockResolvedValue(undefined)
    const onOpenActiveSummary = vi.fn()
    const onCloseActiveRun = vi.fn()

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[second, first]}
          canEdit
          baselineRevision="scr-v2-current"
          activeRunId="run-new"
          onOpenRun={onOpenRun}
          onOpenActiveSummary={onOpenActiveSummary}
          onCloseActiveRun={onCloseActiveRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
        />,
      )
    })

    expect(container.querySelector('.debug-saved-runs-subtitle')?.textContent).toContain('2 of 20 saved')
    expect(container.querySelector('.debug-saved-runs-active-banner')?.textContent).toContain('Viewing saved run: Checkout retry')

    const rows = Array.from(container.querySelectorAll('tbody tr.debug-saved-run-item'))
    expect(rows).toHaveLength(2)
    // Default sort is created_at descending (newest first).
    expect(rows[0].getAttribute('data-saved-run-id')).toBe('run-new')
    expect(rows[0].getAttribute('data-active')).toBe('true')
    expect(rows[0].textContent).toContain('1 VUser')
    expect(rows[0].textContent).toContain('Failed')
    expect(rows[0].textContent).toContain('2 passed, 1 failed')
    expect(rows[0].textContent).toContain('Trimmed')
    expect(rows[0].textContent).toContain('Opened')
    expect(rows[1].textContent).toContain('20 VUsers')
    expect(rows[1].textContent).toContain('Stopped')

    // Selected detail panel defaults to the opened run and shows trimmed evidence details.
    const detail = container.querySelector('.debug-saved-run-detail')!
    expect(detail.textContent).toContain('Checkout retry')
    expect(detail.textContent).toContain('Matches current script')
    expect(detail.textContent).toContain('Some evidence was trimmed when this run was saved (1 screenshot).')

    // Selecting row 2 updates the detail panel without calling onOpenRun.
    await act(async () => {
      rows[1].querySelector<HTMLButtonElement>('.debug-saved-run-select-btn')!.click()
    })
    expect(onOpenRun).not.toHaveBeenCalled()
    expect(detail.textContent).toContain('Load smoke')
    expect(detail.textContent).toContain('Captured under 20 VUsers')
    expect(detail.textContent).toContain('Earlier script revision')

    // Direct JSON and CSV export without opening the run.
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="JSON export for Load smoke"]')!.click()
    })
    expect(onExportRun).toHaveBeenCalledWith(second, 'json')
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="CSV export for Load smoke"]')!.click()
    })
    expect(onExportRun).toHaveBeenCalledWith(second, 'csv')

    // Sort by Run ascending sets aria-sort only on the active column and announces via role=status.
    const runSortBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('thead th button')).find(b => b.textContent?.includes('Run'))!
    await act(async () => {
      runSortBtn.click()
    })
    const headers = Array.from(container.querySelectorAll('thead th'))
    expect(headers[0].getAttribute('aria-sort')).toBe('ascending')
    expect(headers.slice(1).every(th => th.getAttribute('aria-sort') === null)).toBe(true)
    expect(container.querySelector('p.sr-only[role="status"]')?.textContent).toContain('Sorted by Run, ascending, 2 rows')

    // Open action.
    const openBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open Checkout retry"]')!
    await act(async () => {
      openBtn.click()
    })
    expect(onOpenRun).toHaveBeenCalledWith(first)

    // Delete confirmation moves focus into Cancel, disables sibling row actions, and restores focus to Delete on cancel.
    const deleteBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Delete Checkout retry"]')!
    deleteBtn.focus()
    act(() => {
      deleteBtn.click()
    })
    expect(onDeleteRun).not.toHaveBeenCalled()
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Open Checkout retry"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="JSON export for Checkout retry"]')?.disabled).toBe(true)

    const cancelBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Cancel delete Checkout retry"]')!
    expect(document.activeElement).toBe(cancelBtn)
    act(() => {
      cancelBtn.click()
    })
    expect(container.querySelector('button[aria-label="Confirm delete Checkout retry"]')).toBeNull()
    expect(document.activeElement).toBe(container.querySelector<HTMLButtonElement>('button[aria-label="Delete Checkout retry"]'))

    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Checkout retry"]')!.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Checkout retry"]')!.click()
    })
    expect(onDeleteRun).toHaveBeenCalledWith(first)

    // Active banner buttons invoke callbacks.
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.debug-saved-runs-active-banner button')).find(b => b.textContent === 'View summary')!.click()
      Array.from(container.querySelectorAll<HTMLButtonElement>('.debug-saved-runs-active-banner button')).find(b => b.textContent === 'Close saved run')!.click()
    })
    expect(onOpenActiveSummary).toHaveBeenCalledTimes(1)
    expect(onCloseActiveRun).toHaveBeenCalledTimes(1)
  })

  it('filters by search query, outcome, mode, and current revision, and clears filters', async () => {
    const currentSingle = makeSavedHeader({
      id: 'run-a',
      name: 'Alpha current',
      outcome: 'passed',
      script_content_revision: 'rev-now',
    })
    const olderMulti = makeSavedHeader({
      id: 'run-b',
      name: 'Beta contention',
      mode: 'concurrency',
      vusers: 10,
      outcome: 'failed',
      note: 'Deadlock on checkout',
      script_content_revision: 'rev-old',
      header: {
        outcome: 'failed',
        protocol: 'http',
        vusers: 10,
        stop_mode: 'iterations',
        iterations: 40,
        error_rate: 0.125,
        elapsed_ms: 3500,
        started_at: '2026-06-01T10:00:00Z',
        completed_at: '2026-06-01T10:00:03.5Z',
        evidence_trimmed: false,
      },
    })

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[currentSingle, olderMulti]}
          baselineRevision="rev-now"
          onOpenRun={vi.fn()}
          onDeleteRun={vi.fn()}
        />,
      )
    })

    const searchInput = container.querySelector<HTMLInputElement>('input[type="search"]')!
    const setInputValue = (el: HTMLInputElement | HTMLSelectElement, val: string) => {
      const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
      Object.getOwnPropertyDescriptor(proto, 'value')!.set!.call(el, val)
      el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
    }

    await act(async () => {
      setInputValue(searchInput, 'Deadlock')
    })
    expect(container.querySelectorAll('tbody tr.debug-saved-run-item')).toHaveLength(1)
    expect(container.querySelector('tbody tr')?.textContent).toContain('Beta contention')

    const selects = Array.from(container.querySelectorAll<HTMLSelectElement>('.debug-saved-runs-toolbar select'))
    const revisionSelect = selects[2]
    await act(async () => {
      setInputValue(revisionSelect, 'current')
    })
    expect(container.querySelectorAll('tbody tr.debug-saved-run-item')).toHaveLength(0)
    expect(container.textContent).toContain('No saved runs match these filters.')

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Clear filters')!.click()
    })
    expect(container.querySelectorAll('tbody tr.debug-saved-run-item')).toHaveLength(2)
  })

  it('shows read-only catalog and detail view without open, export, or delete controls for viewers', async () => {
    const saved = makeSavedHeader()
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[saved]}
          canEdit={false}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('Checkout baseline')
    expect(container.textContent).toContain('1 VUser')
    expect(container.textContent).toContain('4 passed, 0 failed')
    expect(container.textContent).toContain('Project editors can open, export, or delete saved runs.')
    expect(container.querySelector('button[aria-label="Open Checkout baseline"]')).toBeNull()
    expect(container.querySelector('button[aria-label="JSON export for Checkout baseline"]')).toBeNull()
    expect(container.querySelector('button[aria-label="Delete Checkout baseline"]')).toBeNull()
  })

  it('surfaces open, export, and delete failures cleanly in role=alert', async () => {
    const saved = makeSavedHeader()
    const onDeleteRun = vi.fn().mockRejectedValue(new Error('Permission denied'))

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[saved]}
          canEdit
          onOpenRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })

    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Checkout baseline"]')!.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Checkout baseline"]')!.click()
    })

    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Permission denied')
  })

  it('renders unsaved draft, loading, and empty states clearly', async () => {
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId={null}
          runs={[]}
          onOpenRun={vi.fn()}
          onDeleteRun={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('Save this script to keep debug runs.')

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[]}
          loading
          onOpenRun={vi.fn()}
          onDeleteRun={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('Loading saved debug runs…')

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[]}
          loading={false}
          onOpenRun={vi.fn()}
          onDeleteRun={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('No saved debug runs yet.')
  })

  it('tracks independent multi-row exporting locks, guards in-flight open during delete confirmation, and moves focus cleanly after delete', async () => {
    const first = makeSavedHeader({ id: 'run-a', name: 'Run Alpha', created_at: '2026-06-03T10:01:00Z' })
    const second = makeSavedHeader({ id: 'run-b', name: 'Run Beta', mode: 'concurrency', vusers: 4, created_at: '2026-06-02T10:01:00Z' })
    const third = makeSavedHeader({ id: 'run-c', name: 'Run Gamma', created_at: '2026-06-01T10:01:00Z' })
    const onDeleteRun = vi.fn().mockResolvedValue(undefined)

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second, third]}
          exportingRunKeys={new Set(['run-a:json', 'run-b:csv'])}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })

    expect(container.querySelector<HTMLButtonElement>('button[aria-label="JSON export for Run Alpha"]')?.textContent).toBe('Exporting…')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="CSV export for Run Beta"]')?.textContent).toBe('Exporting…')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Open Run Alpha"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Open Run Beta"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Open Run Gamma"]')?.disabled).toBe(false)

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second, third]}
          deletingRunIds={new Set(['run-a', 'run-b'])}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Alpha"]')?.textContent).toBe('Deleting…')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Alpha"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Open Run Alpha"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="JSON export for Run Alpha"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Beta"]')?.textContent).toBe('Deleting…')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Beta"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="CSV export for Run Beta"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Gamma"]')?.disabled).toBe(false)

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })

    // Opening delete confirmation then toggling openingRunId disables Confirm delete and Cancel.
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Alpha"]')!.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          openingRunId="run-a"
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Run Alpha"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Cancel delete Run Alpha"]')?.disabled).toBe(true)

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })

    // Selecting Row Beta while Row Alpha's delete is pending preserves user focus on Row Beta.
    let resolvePendingDelete!: () => void
    onDeleteRun.mockImplementationOnce(() => new Promise<void>(done => { resolvePendingDelete = done }))
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Run Alpha"]')!.click()
    })
    const betaSelectBtn = container.querySelector<HTMLButtonElement>('tr[data-saved-run-id="run-b"] .debug-saved-run-select-btn')!
    await act(async () => {
      betaSelectBtn.focus()
      betaSelectBtn.click()
    })
    expect(document.activeElement).toBe(betaSelectBtn)
    await act(async () => {
      resolvePendingDelete()
      await Promise.resolve()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[second]}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })
    expect(document.activeElement).toBe(betaSelectBtn)

    // Deleting the last remaining row when confirm button unmounts moves focus to the Saved runs heading.
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Alpha"]')!.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Run Alpha"]')!.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[second]}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })
    expect(document.activeElement).toBe(
      container.querySelector('tr[data-saved-run-id="run-b"] .debug-saved-run-select-btn'),
    )

    // Deleting the last remaining row moves focus to the Saved runs heading.
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Beta"]')!.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Run Beta"]')!.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[]}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
        />,
      )
    })
    expect(document.activeElement).toBe(container.querySelector('.debug-saved-runs-heading h2'))
  })

  it('restores focus when delete rejects after disabled blur and clears actionError on Refresh or empty runs', async () => {
    const first = makeSavedHeader({ id: 'run-fail-1', name: 'Run Failing' })
    let rejectDelete!: (reason: Error) => void
    const onDeleteRun = vi.fn().mockImplementationOnce(
      () => new Promise<void>((_resolve, reject) => { rejectDelete = reject }),
    )
    const onRefresh = vi.fn()

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first]}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })

    const deleteBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Failing"]')!
    deleteBtn.focus()
    act(() => {
      deleteBtn.click()
    })
    const cancelBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Cancel delete Run Failing"]')!
    const confirmBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Run Failing"]')!
    expect(document.activeElement).toBe(cancelBtn)

    // Simulate clicking Confirm delete where disabling the focused button drops focus to body in real browsers.
    confirmBtn.focus()
    await act(async () => {
      confirmBtn.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first]}
          deletingRunIds={new Set(['run-fail-1'])}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
      confirmBtn.blur()
    })
    expect(document.activeElement).toBe(document.body)

    await act(async () => {
      rejectDelete(new Error('Server delete failed'))
      await Promise.resolve()
    })
    // Parent clears deletingRunIds as soon as delete settles -> focus restores cleanly to enabled Cancel button.
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first]}
          deletingRunIds={new Set()}
          onOpenRun={vi.fn()}
          onExportRun={vi.fn()}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Server delete failed')
    expect(document.activeElement).toBe(container.querySelector('button[aria-label="Cancel delete Run Failing"]'))

    // Clicking Refresh clears stale actionError.
    await act(async () => {
      container.querySelector<HTMLButtonElement>('.debug-saved-runs-header-actions button')!.click()
    })
    expect(onRefresh).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[role="alert"]')).toBeNull()

    // Exit delete confirmation, then fail export to populate actionError and confirm emptying runs clears it.
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Cancel delete Run Failing"]')!.click()
    })
    const onExportRun = vi.fn().mockRejectedValueOnce(new Error('Export expired'))
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first]}
          onOpenRun={vi.fn()}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="JSON export for Run Failing"]')!.click()
      await Promise.resolve()
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Export expired')
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[]}
          onOpenRun={vi.fn()}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })

  it('restores focus after disabled blur on Open error, Export, Refresh, and scopeResetVersion while preserving moved focus', async () => {
    const first = makeSavedHeader({ id: 'run-focus-1', name: 'Run Focus Alpha', mode: 'concurrency', vusers: 2, created_at: '2026-06-03T10:00:00Z' })
    const second = makeSavedHeader({ id: 'run-focus-2', name: 'Run Focus Beta', created_at: '2026-06-02T10:00:00Z' })

    let rejectOpen!: (reason: Error) => void
    const onOpenRun = vi.fn().mockImplementationOnce(() => new Promise<void>((_res, rej) => { rejectOpen = rej }))
    let resolveExport!: () => void
    let rejectExport!: (reason: Error) => void
    const onExportRun = vi.fn()
      .mockImplementationOnce(() => new Promise<void>(res => { resolveExport = res }))
      .mockImplementationOnce(() => new Promise<void>((_res, rej) => { rejectExport = rej }))
    const onRefresh = vi.fn()
    let rejectDelete!: (reason: Error) => void
    const onDeleteRun = vi.fn().mockImplementationOnce(() => new Promise<void>((_res, rej) => { rejectDelete = rej }))

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })

    // 1. Open rejects after disabled-blur -> focus restores to Open button.
    const rowOpenBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open Run Focus Alpha"]')!
    rowOpenBtn.focus()
    await act(async () => {
      rowOpenBtn.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          openingRunId="run-focus-1"
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
      rowOpenBtn.blur()
    })
    expect(document.activeElement).toBe(document.body)
    await act(async () => {
      rejectOpen(new Error('Open failed'))
      await Promise.resolve()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          openingRunId={null}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Open failed')
    expect(document.activeElement).toBe(container.querySelector('button[aria-label="Open Run Focus Alpha"]'))

    // 2. Direct JSON export completes after disabled-blur -> focus restores to row JSON button.
    const rowJsonBtn = container.querySelector<HTMLButtonElement>('button[aria-label="JSON export for Run Focus Alpha"]')!
    rowJsonBtn.focus()
    await act(async () => {
      rowJsonBtn.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          exportingRunKeys={new Set(['run-focus-1:json'])}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
      rowJsonBtn.blur()
    })
    await act(async () => {
      resolveExport()
      await Promise.resolve()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          exportingRunKeys={new Set()}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    expect(document.activeElement).toBe(container.querySelector('button[aria-label="JSON export for Run Focus Alpha"]'))

    // 3. Detail Export JSON fails after disabled-blur -> focus restores to Detail Export JSON button.
    const detailJsonBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Export JSON for Run Focus Alpha"]')!
    detailJsonBtn.focus()
    await act(async () => {
      detailJsonBtn.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          exportingRunKeys={new Set(['run-focus-1:json'])}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
      detailJsonBtn.blur()
    })
    await act(async () => {
      rejectExport(new Error('Export failed'))
      await Promise.resolve()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          exportingRunKeys={new Set()}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Export failed')
    expect(document.activeElement).toBe(container.querySelector('button[aria-label="Export JSON for Run Focus Alpha"]'))

    // 4. Refresh completes after disabled-blur -> focus restores to Refresh button.
    const refreshBtn = container.querySelector<HTMLButtonElement>('.debug-saved-runs-header-actions button')!
    refreshBtn.focus()
    act(() => {
      refreshBtn.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          loading
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
      refreshBtn.blur()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          runs={[first, second]}
          loading={false}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    expect(document.activeElement).toBe(container.querySelector('.debug-saved-runs-header-actions button'))

    // 5. Moving focus to Row Beta while Row Alpha delete rejects preserves Row Beta focus.
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Focus Alpha"]')!.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Run Focus Alpha"]')!.click()
    })
    const betaSelectBtn = container.querySelector<HTMLButtonElement>('tr[data-saved-run-id="run-focus-2"] .debug-saved-run-select-btn')!
    betaSelectBtn.focus()
    await act(async () => {
      rejectDelete(new Error('Delete conflict'))
      await Promise.resolve()
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Delete conflict')
    expect(document.activeElement).toBe(betaSelectBtn)

    // 6. Switching to unsaved script (!scriptId) clears actionError, and scopeResetVersion clears confirm state + orphaned focus.
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Cancel delete Run Focus Alpha"]')!.click()
    })
    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId={null}
          runs={[first, second]}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    expect(container.querySelector('[role="alert"]')).toBeNull()

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          scopeResetVersion={0}
          runs={[first, second]}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run Focus Alpha"]')!.click()
    })
    const confirmResetBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Run Focus Alpha"]')!
    confirmResetBtn.focus()
    confirmResetBtn.blur()
    expect(document.activeElement).toBe(document.body)

    await act(async () => {
      root.render(
        <DebugSavedRuns
          scriptId="script-1"
          scopeResetVersion={1}
          runs={[first, second]}
          onOpenRun={onOpenRun}
          onExportRun={onExportRun}
          onDeleteRun={onDeleteRun}
          onRefresh={onRefresh}
        />,
      )
    })
    expect(container.querySelector('button[aria-label="Confirm delete Run Focus Alpha"]')).toBeNull()
    expect(document.activeElement).toBe(
      container.querySelector('tr[data-saved-run-id="run-focus-1"] .debug-saved-run-select-btn'),
    )
  })

  it('keeps live confirm focus from dropping on scopeResetVersion, never steals external or dialog focus, isolates row tokens, and restores banner/filter unmounts', async () => {
    const first = makeSavedHeader({ id: 'run-r7-a', name: 'Run R7 Alpha', created_at: '2026-06-03T10:00:00Z' })
    const second = makeSavedHeader({ id: 'run-r7-b', name: 'Run R7 Beta', created_at: '2026-06-02T10:00:00Z' })

    let rejectOpenA!: (reason: Error) => void
    const onOpenRun = vi.fn().mockImplementation(() => new Promise<void>((_res, rej) => { rejectOpenA = rej }))
    let resolveExport!: () => void
    const onExportRun = vi.fn().mockImplementationOnce(() => new Promise<void>(res => { resolveExport = res }))
    let resolveDelete!: () => void
    const onDeleteRun = vi.fn().mockImplementation(() => new Promise<void>(res => { resolveDelete = res }))
    const onRefresh = vi.fn()
    const onCloseActiveRun = vi.fn()

    const renderHarness = async (opts: {
      runs?: typeof first[]
      scopeResetVersion?: number
      activeRunId?: string | null
      openingRunId?: string | null
      deletingRunIds?: ReadonlySet<string>
      exportingRunKeys?: ReadonlySet<string>
      loading?: boolean
      showDialog?: boolean
    } = {}) => {
      await act(async () => {
        root.render(
          <>
            <button id="ext-btn" type="button">External control</button>
            <DebugSavedRuns
              scriptId="script-1"
              scopeResetVersion={opts.scopeResetVersion ?? 0}
              runs={opts.runs ?? [first, second]}
              activeRunId={opts.activeRunId ?? null}
              openingRunId={opts.openingRunId ?? null}
              deletingRunIds={opts.deletingRunIds}
              exportingRunKeys={opts.exportingRunKeys}
              loading={opts.loading ?? false}
              onOpenRun={onOpenRun}
              onExportRun={onExportRun}
              onDeleteRun={onDeleteRun}
              onRefresh={onRefresh}
              onCloseActiveRun={onCloseActiveRun}
            />
            {opts.showDialog && (
              <div role="dialog" aria-modal="true" aria-label="Sample modal">
                <button id="dlg-btn" type="button">Dialog action</button>
              </div>
            )}
          </>,
        )
      })
    }

    // 1. Live confirmation focus on Cancel moves cleanly to select trigger on scopeResetVersion increment (no manual .blur()).
    await renderHarness({ scopeResetVersion: 0 })
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run R7 Alpha"]')!.click()
    })
    expect(document.activeElement).toBe(container.querySelector('button[aria-label="Cancel delete Run R7 Alpha"]'))

    await renderHarness({ scopeResetVersion: 1 })
    expect(container.querySelector('button[aria-label="Cancel delete Run R7 Alpha"]')).toBeNull()
    expect(document.activeElement).toBe(
      container.querySelector('tr[data-saved-run-id="run-r7-a"] .debug-saved-run-select-btn'),
    )

    // 2. Live focus outside workspace (external button or open dialog) is NEVER stolen when async ops finish or scope resets.
    const extBtn = () => container.querySelector<HTMLButtonElement>('#ext-btn')!
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="JSON export for Run R7 Alpha"]')!.click()
    })
    await renderHarness({ scopeResetVersion: 1, exportingRunKeys: new Set(['run-r7-a:json']) })
    extBtn().focus()
    expect(document.activeElement).toBe(extBtn())
    await act(async () => {
      resolveExport()
      await Promise.resolve()
    })
    await renderHarness({ scopeResetVersion: 1, exportingRunKeys: new Set() })
    expect(document.activeElement).toBe(extBtn())

    act(() => {
      container.querySelector<HTMLButtonElement>('.debug-saved-runs-header-actions button')!.click()
    })
    await renderHarness({ scopeResetVersion: 1, loading: true })
    extBtn().focus()
    await renderHarness({ scopeResetVersion: 1, loading: false })
    expect(document.activeElement).toBe(extBtn())

    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Open Run R7 Alpha"]')!.click()
    })
    await renderHarness({ scopeResetVersion: 1, openingRunId: 'run-r7-a' })
    extBtn().focus()
    await act(async () => {
      rejectOpenA(new Error('Open A blocked'))
      await Promise.resolve()
    })
    await renderHarness({ scopeResetVersion: 1, openingRunId: null })
    expect(document.activeElement).toBe(extBtn())

    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run R7 Alpha"]')!.click()
    })
    await renderHarness({ scopeResetVersion: 1, showDialog: true })
    const dlgBtn = container.querySelector<HTMLButtonElement>('#dlg-btn')!
    dlgBtn.focus()
    await renderHarness({ scopeResetVersion: 2, showDialog: true })
    expect(document.activeElement).toBe(dlgBtn)
    await renderHarness({ scopeResetVersion: 2, showDialog: false })

    // 3. Stale Row A Open rejection does not overwrite Row B's newer after-delete focus token.
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Open Run R7 Alpha"]')!.click()
    })
    await renderHarness({ scopeResetVersion: 2, openingRunId: 'run-r7-a' })
    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Run R7 Beta"]')!.click()
    })
    const confirmBetaBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Run R7 Beta"]')!
    confirmBetaBtn.focus()
    await act(async () => {
      confirmBetaBtn.click()
      confirmBetaBtn.blur()
    })
    await act(async () => {
      rejectOpenA(new Error('Row A stale open error'))
      await Promise.resolve()
    })
    await renderHarness({ scopeResetVersion: 2, openingRunId: null, deletingRunIds: new Set(['run-r7-b']) })
    await act(async () => {
      resolveDelete()
      await Promise.resolve()
    })
    await renderHarness({ scopeResetVersion: 2, runs: [first], deletingRunIds: new Set() })
    expect(document.activeElement).toBe(
      container.querySelector('tr[data-saved-run-id="run-r7-a"] .debug-saved-run-select-btn'),
    )

    // 4. Close saved run banner and both Clear filters buttons restore focus instead of dropping to body.
    await renderHarness({ scopeResetVersion: 2, runs: [first, second], activeRunId: 'run-r7-a' })
    const closeBannerBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.debug-saved-runs-active-banner button'))
      .find(b => b.textContent === 'Close saved run')!
    closeBannerBtn.focus()
    act(() => {
      closeBannerBtn.click()
    })
    await renderHarness({ scopeResetVersion: 2, runs: [first, second], activeRunId: null })
    expect(document.activeElement).toBe(
      container.querySelector('tr[data-saved-run-id="run-r7-a"] .debug-saved-run-select-btn'),
    )

    const setSearchValue = (val: string) => {
      const input = container.querySelector<HTMLInputElement>('input[type="search"]')!
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, val)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    }

    await act(async () => { setSearchValue('NoSuchRun') })
    const clearBtns = Array.from(container.querySelectorAll<HTMLButtonElement>('.debug-saved-runs-workspace button'))
      .filter(b => b.textContent === 'Clear filters')
    expect(clearBtns).toHaveLength(2)
    const emptyClearBtn = clearBtns[1]
    emptyClearBtn.focus()
    await act(async () => { emptyClearBtn.click() })
    expect(document.activeElement).toBe(container.querySelector('input[type="search"]'))

    await act(async () => { setSearchValue('Beta') })
    const toolbarClearBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.debug-saved-runs-toolbar button'))
      .find(b => b.textContent === 'Clear filters')!
    toolbarClearBtn.focus()
    await act(async () => { toolbarClearBtn.click() })
    expect(document.activeElement).toBe(container.querySelector('input[type="search"]'))

    // 5. focusRequest moves orphaned focus to requested row or heading, without stealing external/dialog focus.
    const onFocusRequestConsumed = vi.fn()
    const renderFocusRequest = async (focusRequest: { id: number; runId?: string | null }, opts?: { showDialog?: boolean }) => {
      await act(async () => {
        root.render(
          <>
            <button id="ext-btn" type="button">External control</button>
            <DebugSavedRuns
              scriptId="script-1"
              scopeResetVersion={2}
              focusRequest={focusRequest}
              onFocusRequestConsumed={onFocusRequestConsumed}
              runs={[first, second]}
              onOpenRun={onOpenRun}
              onExportRun={onExportRun}
              onDeleteRun={onDeleteRun}
              onRefresh={onRefresh}
              onCloseActiveRun={onCloseActiveRun}
            />
            {opts?.showDialog && (
              <div role="dialog" aria-modal="true" aria-label="Sample modal">
                <button id="dlg-btn" type="button">Dialog action</button>
              </div>
            )}
          </>,
        )
      })
    }

    (document.activeElement as HTMLElement | null)?.blur()
    expect(document.activeElement).toBe(document.body)
    await renderFocusRequest({ id: 1, runId: 'run-r7-a' })
    expect(document.activeElement).toBe(
      container.querySelector('tr[data-saved-run-id="run-r7-a"] .debug-saved-run-select-btn'),
    )
    expect(onFocusRequestConsumed).toHaveBeenLastCalledWith(1)

    ;(document.activeElement as HTMLElement | null)?.blur()
    await renderFocusRequest({ id: 2, runId: 'missing-id' })
    expect(document.activeElement).toBe(container.querySelector('.debug-saved-runs-heading h2'))
    expect(onFocusRequestConsumed).toHaveBeenLastCalledWith(2)

    extBtn().focus()
    await renderFocusRequest({ id: 3, runId: 'run-r7-a' })
    expect(document.activeElement).toBe(extBtn())
    expect(onFocusRequestConsumed).toHaveBeenLastCalledWith(3)

    await renderFocusRequest({ id: 4, runId: 'run-r7-a' }, { showDialog: true })
    expect(onFocusRequestConsumed).toHaveBeenLastCalledWith(4)
    const modalBtn = container.querySelector<HTMLButtonElement>('#dlg-btn')!
    modalBtn.focus()
    await renderFocusRequest({ id: 5, runId: 'run-r7-a' }, { showDialog: true })
    expect(document.activeElement).toBe(modalBtn)
    expect(onFocusRequestConsumed).toHaveBeenLastCalledWith(5)
    await renderFocusRequest({ id: 5, runId: 'run-r7-a' }, { showDialog: true })
    expect(onFocusRequestConsumed).toHaveBeenCalledTimes(5)
  })
})
