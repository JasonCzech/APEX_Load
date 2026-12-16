// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { GoalConfig } from '../types/goals'
import GoalCalibrationReceipt from './GoalCalibrationReceipt'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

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

function show(goalConfig: GoalConfig) {
  act(() => root.render(<GoalCalibrationReceipt goalConfig={goalConfig} />))
}

describe('GoalCalibrationReceipt', () => {
  it('renders nothing for a run that was not calibrated', () => {
    show({ target_average_tps: 10 })
    expect(container.innerHTML).toBe('')
  })

  it('lists each group with its cycle and pacing', () => {
    show({ calibration: { groups: {
      Search: { group: 'Search', transactions_per_iter: 2, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, projected_peak_iter_ms: 1861, calibrated_cycle_ms: 2327, baseline_think_cushion_ms: 1927, recommended_peak_vusers: 131, pacing_applied: true },
      Stream: { group: 'Stream', deferred: true, deferred_reason: 'open-workload groups set their own arrival rate', transactions_per_iter: 0, step1_tps: 0, step1_iter_ms: 0, step1_art_ms: 0, projected_peak_iter_ms: 0, calibrated_cycle_ms: 0, baseline_think_cushion_ms: 0, recommended_peak_vusers: 0 },
    } } })
    expect(container.querySelector('h3')?.textContent).toBe('Goal calibration')
    const rows = [...container.querySelectorAll('tbody tr')].map(row => row.textContent || '')
    expect(rows[0]).toContain('Search')
    expect(rows[0]).toContain('2.33 s')
    expect(rows[0]).toContain('Applied')
    expect(rows[1]).toContain('not calibrated')
    expect(rows[1]).toContain('open-workload groups set their own arrival rate')
  })
})
