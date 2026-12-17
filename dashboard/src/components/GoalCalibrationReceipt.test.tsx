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

  it('lists each group as a column with its measures, cycle and pacing', () => {
    show({ calibration: { groups: {
      Search: { group: 'Search', transactions_per_iter: 2, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, step2_tps: 18, step2_iter_ms: 520, step2_art_ms: 240, latency_slope_ms_per_tps: 9.2, warmup_iter_ms: 700, projected_peak_iter_ms: 1861, calibrated_cycle_ms: 2327, baseline_think_cushion_ms: 1927, recommended_peak_vusers: 131, recommended_start_vusers: 30, recommended_min_vusers: 15, recommended_max_vusers: 170, applied_start_vusers: 30, pacing_applied: true, measured_by: 'editor' },
      Stream: { group: 'Stream', deferred: true, deferred_reason: 'open-workload groups set their own arrival rate', transactions_per_iter: 0, step1_tps: 0, step1_iter_ms: 0, step1_art_ms: 0, projected_peak_iter_ms: 0, calibrated_cycle_ms: 0, baseline_think_cushion_ms: 0, recommended_peak_vusers: 0 },
    } } })
    // No mode means auto: the receipts were used.
    expect(container.querySelector('h3')?.textContent).toBe('Goal calibration')
    const headers = [...container.querySelectorAll('thead th')].map(cell => cell.textContent || '')
    expect(headers[0]).toBe('Measure')
    expect(headers[1]).toContain('Search')
    expect(headers[1]).toContain('Measured in the scenario editor')
    expect(headers[2]).toContain('not calibrated')
    expect(headers[2]).toContain('open-workload groups set their own arrival rate')
    const rows = Object.fromEntries([...container.querySelectorAll('tbody tr')].map(row => [row.querySelector('th')?.textContent, [...row.querySelectorAll('td')].map(cell => cell.textContent)]))
    expect(rows['Calibrated cycle']).toEqual(['2.33 s', '—'])
    expect(rows['Step 2']).toEqual(['18.0 TPS · 520 ms iteration · 240 ms response time', '—'])
    expect(rows['Latency slope']).toEqual(['9.20 ms per TPS', '—'])
    expect(rows['Think-time cushion']).toEqual(['1.93 s', '—'])
    expect(rows['Warm-up iteration']).toEqual(['700 ms', '—'])
    expect(rows['Recommended VUser bounds']).toEqual(['15–170', '—'])
    expect(rows['Starting VUsers applied']).toEqual(['30', '—'])
    expect(rows.Pacing).toEqual(['Applied', '—'])
    expect(container.querySelectorAll('tbody th[scope="row"]').length).toBe(container.querySelectorAll('tbody tr').length)
  })

  it('says stored receipts were not used while calibration was off, and calibrated ones were', () => {
    const groups = { Shop: { group: 'Shop', transactions_per_iter: 2, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1200, baseline_think_cushion_ms: 800, recommended_peak_vusers: 60 } }
    show({ calibration: { pre_run_mode: 'disabled', groups } })
    expect(container.textContent).toContain('Calibration was off for this run')
    expect(container.textContent).not.toContain('Before load started')
    show({ calibration: { pre_run_mode: 'auto', groups } })
    expect(container.querySelector('h3')?.textContent).toBe('Goal calibration')
    expect(container.textContent).toContain('before load started or earlier in the scenario editor')
    act(() => root.render(<GoalCalibrationReceipt goalConfig={{ calibration: { pre_run_mode: 'disabled', groups } }} context="worksheet" />))
    expect(container.querySelector('h6')?.textContent).toBe('Calibration results · stored, not used')
    expect(container.textContent).toContain('Calibration is off, so these stored receipts are not used.')
  })
})
