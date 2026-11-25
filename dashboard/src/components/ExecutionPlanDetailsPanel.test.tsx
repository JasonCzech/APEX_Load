// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ExecutionPlanDetailsPanel from './ExecutionPlanDetailsPanel'
import type { ExecutionPlanListItem } from '../types/executionPlans'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ExecutionPlanDetailsPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => { root.unmount() })
    container.remove()
    vi.clearAllMocks()
  })

  it('renders every ordered entry without card truncation and wires quick actions', async () => {
    const plan: ExecutionPlanListItem = {
      id: 'plan-1',
      name: 'Nightly Regression',
      project_id: 'project-1',
      run_mode: 'sequential',
      overlap_policy: 'queue',
      application_id: 'app-1',
      release_id: 'rel-1',
      revision: 3,
      created_at: '2026-05-01T00:00:00Z',
      updated_at: '2026-05-12T00:00:00Z',
      entries: Array.from({ length: 7 }, (_, index) => ({
        order: index,
        scenario_id: `scn-${index + 1}`,
        scenario_name: `Scenario Step ${index + 1}`,
        enabled: index !== 6,
        failure_policy: index % 2 === 0 ? 'halt' : 'skip',
        data_pools: [],
      })),
    }
    const onRun = vi.fn()
    const onEdit = vi.fn()

    await act(async () => {
      root.render(
        <ExecutionPlanDetailsPanel
          inspection={{
            plan,
            releaseNames: { applications: { 'app-1': 'Storefront' }, releases: { 'rel-1': 'PI31' } },
            clock: Date.now(),
            busy: false,
            canManage: true,
            entryScenarioName: entry => entry.scenario_name || entry.scenario_id,
            onRun,
            onEdit,
            onSchedules: vi.fn(),
            onApprovals: vi.fn(),
            onDelete: vi.fn(),
          }}
        />,
      )
    })

    expect(container.textContent).toContain('Nightly Regression')
    expect(container.textContent).toContain('Ordered entries (7)')
    expect(container.textContent).toContain('7. Scenario Step 7')
    expect(container.textContent).toContain('Turned off')
    const kvText = container.querySelector('.settings-help-kv')?.textContent || ''
    expect(kvText).toContain('Created')
    expect(kvText).toContain('Updated')
    const runBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Run')
    const editBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Edit')
    await act(async () => { runBtn?.click() })
    await act(async () => { editBtn?.click() })
    expect(onRun).toHaveBeenCalledWith(plan)
    expect(onEdit).toHaveBeenCalledWith(plan)
  })
})
