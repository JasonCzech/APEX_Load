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
    evidence_bytes: 1024,
    created_by: 'editor@example.test',
    created_at: '2026-06-01T10:01:00Z',
    expires_at: '2026-08-30T10:01:00Z',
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

  it('renders newest-first saved headers, badges, open action, and confirmed delete for editors', async () => {
    const first = makeSavedHeader({
      id: 'run-new',
      name: 'Checkout retry',
      outcome: 'failed',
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
      },
    })
    const second = makeSavedHeader({
      id: 'run-multi',
      name: 'Load smoke',
      mode: 'concurrency',
      vusers: 20,
      outcome: 'stopped',
      note: '',
    })

    const onOpenRun = vi.fn().mockResolvedValue(undefined)
    const onDeleteRun = vi.fn().mockResolvedValue(undefined)

    await act(async () => {
      root.render(
        <DebugSavedRuns
          runs={[first, second]}
          canEdit
          activeRunId="run-new"
          onOpenRun={onOpenRun}
          onDeleteRun={onDeleteRun}
        />,
      )
    })

    expect(container.querySelector('summary')?.textContent).toBe('Saved runs (2)')
    const items = Array.from(container.querySelectorAll('.debug-saved-run-item'))
    expect(items).toHaveLength(2)
    expect(items[0].getAttribute('data-active')).toBe('true')
    expect(items[0].textContent).toContain('1 VUser')
    expect(items[0].textContent).toContain('Failed')
    expect(items[0].textContent).toContain('2 passed, 1 failed')
    expect(items[0].textContent).toContain('Trimmed')
    expect(items[0].textContent).toContain('editor@example.test')
    expect(items[0].textContent).toContain('Opened')
    expect(items[1].textContent).toContain('20 VUsers')
    expect(items[1].textContent).toContain('Stopped')

    const openBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open Checkout retry"]')!
    await act(async () => {
      openBtn.click()
    })
    expect(onOpenRun).toHaveBeenCalledWith(first)

    const deleteBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Delete Checkout retry"]')!
    act(() => {
      deleteBtn.click()
    })
    expect(onDeleteRun).not.toHaveBeenCalled()

    const cancelBtn = Array.from(items[0].querySelectorAll('button')).find(b => b.textContent === 'Cancel')!
    act(() => {
      cancelBtn.click()
    })
    expect(items[0].querySelector('button[aria-label="Confirm delete Checkout retry"]')).toBeNull()

    act(() => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Delete Checkout retry"]')!.click()
    })
    const confirmBtn = items[0].querySelector<HTMLButtonElement>('button[aria-label="Confirm delete Checkout retry"]')!
    await act(async () => {
      confirmBtn.click()
    })
    expect(onDeleteRun).toHaveBeenCalledWith(first)
  })

  it('shows list headers without single-user open or delete controls for viewers', async () => {
    const saved = makeSavedHeader()
    await act(async () => {
      root.render(
        <DebugSavedRuns
          runs={[saved]}
          canEdit={false}
          onOpenRun={vi.fn()}
          onDeleteRun={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('Checkout baseline')
    expect(container.textContent).toContain('1 VUser')
    expect(container.textContent).toContain('4 passed, 0 failed')
    expect(container.textContent).toContain('Project editors can open or delete saved runs.')
    expect(container.querySelector('button[aria-label="Open Checkout baseline"]')).toBeNull()
    expect(container.querySelector('button[aria-label="Delete Checkout baseline"]')).toBeNull()
  })

  it('surfaces open and delete failures cleanly in role=alert', async () => {
    const saved = makeSavedHeader()
    const onDeleteRun = vi.fn().mockRejectedValue(new Error('Permission denied'))

    await act(async () => {
      root.render(
        <DebugSavedRuns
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

  it('displays concurrency saved run headers and enforces viewer vs editor controls', async () => {
    const conc = makeSavedHeader({
      id: 'run-conc-1',
      name: 'Race check',
      mode: 'concurrency',
      outcome: 'failed',
      vusers: 10,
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
        evidence_trimmed: true,
      },
    })
    const onOpenRun = vi.fn()
    await act(async () => {
      root.render(
        <DebugSavedRuns
          runs={[conc]}
          canEdit
          onOpenRun={onOpenRun}
          onDeleteRun={vi.fn()}
        />,
      )
    })

    expect(container.textContent).toContain('Race check')
    expect(container.textContent).toContain('10 VUsers')
    expect(container.textContent).toContain('40 iterations, 12.5% errors')
    expect(container.textContent).toContain('Trimmed')

    const openBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open Race check"]')!
    expect(openBtn).toBeTruthy()
    act(() => {
      openBtn.click()
    })
    expect(onOpenRun).toHaveBeenCalledWith(conc)

    await act(async () => {
      root.render(
        <DebugSavedRuns
          runs={[conc]}
          canEdit={false}
          onOpenRun={vi.fn()}
          onDeleteRun={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('10 VUsers')
    expect(container.textContent).toContain('40 iterations, 12.5% errors')
    expect(container.querySelector('button[aria-label="Open Race check"]')).toBeNull()
    expect(container.querySelector('button[aria-label="Delete Race check"]')).toBeNull()
  })
})
