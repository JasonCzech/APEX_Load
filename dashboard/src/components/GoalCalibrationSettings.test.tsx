// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { GoalCalibrationProbeRequest, GoalCalibrationProbeResponse, GoalConfig, GoalGroupCalibration } from '../types/goals'
import GoalCalibrationSettings from './GoalCalibrationSettings'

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

const receipt: GoalGroupCalibration = {
  group: 'Checkout', transactions_per_iter: 2, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, step2_tps: 18, step2_iter_ms: 600, step2_art_ms: 260,
  projected_peak_iter_ms: 900, calibrated_cycle_ms: 1200, baseline_think_cushion_ms: 800, recommended_peak_vusers: 60, recommended_start_vusers: 20,
  recommended_min_vusers: 12, recommended_max_vusers: 90, capacity_limited: true,
}

function button(label: string): HTMLButtonElement {
  const found = [...document.body.querySelectorAll('button')].find(element => element.textContent?.startsWith(label))
  if (!found) throw new Error(`no button ${label}: ${document.body.textContent}`)
  return found as HTMLButtonElement
}

async function click(label: string) {
  await act(async () => { button(label).click() })
}

function checkbox(label: string): HTMLInputElement {
  const found = [...container.querySelectorAll('label')].find(element => element.textContent?.includes(label))?.querySelector('input')
  if (!found) throw new Error(`no checkbox ${label}`)
  return found
}

function heldCalibrate() {
  const releases: Array<() => void> = []
  const calibrate = vi.fn((scriptId: string, payload: GoalCalibrationProbeRequest): Promise<GoalCalibrationProbeResponse> => {
    if (payload.dry_run) return Promise.resolve({ script_id: scriptId, content_revision: 'rev-1', target_hosts: ['shop.example.test'], steps: [{ step: 1, tps: 1, seconds: 4 }] })
    return new Promise(resolve => { releases.push(() => resolve({ script_id: scriptId, target_hosts: ['shop.example.test'], receipt: { ...receipt, group: payload.group ?? '' } })) })
  })
  const releaseAll = async () => { await act(async () => { releases.splice(0).forEach(release => release()) }) }
  return { calibrate, releaseAll }
}

let latest: GoalConfig | undefined

function Harness({ initial, calibrate, identity = 'form-1', onApplyBounds }: { initial?: GoalConfig; calibrate: ReturnType<typeof heldCalibrate>['calibrate']; identity?: string; onApplyBounds?: (min: number, max: number) => void }) {
  const [goalConfig, setGoalConfig] = useState<GoalConfig | undefined>(initial)
  latest = goalConfig
  return (
    <GoalCalibrationSettings
      goalConfig={goalConfig}
      onChange={update => setGoalConfig(previous => update(previous))}
      groups={[{ name: 'Checkout', scriptId: 'http-script', peakTps: 100 }]}
      calibrate={calibrate}
      identity={identity}
      onApplyBounds={onApplyBounds}
    />
  )
}

describe('GoalCalibrationSettings', () => {
  it('turns calibration on at the click, keeps it off when unticked mid-probe, and shows the results', async () => {
    const { calibrate, releaseAll } = heldCalibrate()
    act(() => root.render(<Harness calibrate={calibrate} />))
    expect(checkbox('Calibrate scripts before load starts').checked).toBe(false)

    await click('Auto-calibrate scripts now')
    expect(checkbox('Calibrate scripts before load starts').checked).toBe(true)
    await click('Send traffic and calibrate')

    // The author changes their mind while the probe runs.
    await act(async () => { checkbox('Calibrate scripts before load starts').click() })
    await releaseAll()
    expect(latest?.calibration?.pre_run_mode).toBe('disabled')
    expect(latest?.calibration?.groups?.Checkout).toMatchObject({ calibrated_cycle_ms: 1200 })

    const table = container.querySelector('table.goal-calibration-receipt-table')
    expect(table).not.toBeNull()
    expect(container.textContent).toContain('Calibration is off, so these stored receipts are not used.')
    const rows = Object.fromEntries([...table!.querySelectorAll('tbody tr')].map(row => [row.querySelector('th')?.textContent, row.querySelector('td')?.textContent]))
    expect(rows['Transactions per iteration']).toBe('2.00')
    expect(rows['Iteration time, step 1 to step 2']).toBe('400 ms → 600 ms (+50%)')
    expect(rows['Projected iteration at peak']).toBe('900 ms')
    expect(rows['Calibrated cycle']).toBe('1.20 s')
    expect(rows['Think-time cushion']).toBe('800 ms')
    expect(rows['Recommended peak VUsers']).toBe('60')
    expect(rows['Recommended starting VUsers']).toBe('20')
    expect(rows.Pacing).toBeUndefined()
    expect(table!.querySelector('thead')?.textContent).toContain('Capacity limited')
  })

  it('drops a receipt for a form that is no longer being edited', async () => {
    const { calibrate, releaseAll } = heldCalibrate()
    act(() => root.render(<Harness calibrate={calibrate} />))
    await click('Auto-calibrate scripts now')
    await click('Send traffic and calibrate')
    act(() => root.render(<Harness calibrate={calibrate} identity="form-2" />))
    await releaseAll()
    expect(latest?.calibration?.groups).toBeUndefined()
    expect(container.querySelector('table.goal-calibration-receipt-table')).toBeNull()
  })

  it('edits headroom and pacing, and applies the recommended bounds only when asked', async () => {
    const onApplyBounds = vi.fn()
    const { calibrate } = heldCalibrate()
    act(() => root.render(<Harness calibrate={calibrate} onApplyBounds={onApplyBounds} initial={{ min_vusers: 5, max_vusers: 50, calibration: { pre_run_mode: 'auto', groups: { Checkout: receipt, Removed: { ...receipt, group: 'Removed' } } } }} />))
    const headroom = container.querySelector<HTMLInputElement>('input[type="number"]')!
    expect(headroom.labels?.[0]?.textContent).toBe('Calibration headroom')
    expect(headroom.value).toBe('25')
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
      setter.call(headroom, '60')
      headroom.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(latest?.calibration?.headroom_pct).toBe(60)
    await click('Auto-calibrate scripts now')
    expect(calibrate.mock.calls[0][1]).toMatchObject({ dry_run: true, headroom_pct: 60 })
    await click('Cancel')
    await act(async () => { checkbox('Apply the calibrated cycle as pacing').click() })
    expect(latest?.calibration?.apply_cycle_pacing).toBe(false)

    // Only the current group's suggestion counts; nothing changes until clicked.
    expect(onApplyBounds).not.toHaveBeenCalled()
    await click('Use recommended VUser bounds (12–90)')
    expect(onApplyBounds).toHaveBeenCalledWith(12, 90)
    expect(container.textContent).toContain('Min VUsers set to 12 and max VUsers to 90 (were 5 and 50).')
  })

  it('keeps the results when the recommended bounds still fit them, and says nothing about measuring again', async () => {
    const { calibrate } = heldCalibrate()
    const current = { ...receipt, capacity_limited: false, peak_tps: 100, max_vusers: 50, headroom_pct: 25 }
    act(() => root.render(<Harness calibrate={calibrate} initial={{ min_vusers: 5, max_vusers: 50, calibration: { pre_run_mode: 'auto', groups: { Checkout: current } } }} />))
    expect(button('Use recommended VUser bounds').parentElement!.textContent).not.toContain('measure again')
    await click('Use recommended VUser bounds (12–90)')
    expect(latest).toMatchObject({ min_vusers: 12, max_vusers: 90 })
    // 90 still carries the 60 recommended peak VUsers: the receipt is reused.
    expect(container.querySelector('.goal-calibration-settings > [role="status"]')!.textContent).toBe('Min VUsers set to 12 and max VUsers to 90 (were 5 and 50).')
    expect(container.querySelector('[data-out-of-date]')).toBeNull()
  })

  it('says the next run measures again when the recommended bounds no longer fit a result, and marks it out of date', async () => {
    const { calibrate } = heldCalibrate()
    // Its share of max VUsers shortened the cycle (892 ms fits 50 VUsers, the
    // free fit is 1125 ms), so it fits no other share.
    const current = { ...receipt, calibrated_cycle_ms: 892, peak_tps: 100, max_vusers: 50, headroom_pct: 25 }
    act(() => root.render(<Harness calibrate={calibrate} initial={{ min_vusers: 5, max_vusers: 50, calibration: { pre_run_mode: 'auto', groups: { Checkout: current } } }} />))
    const consequence = 'With these bounds the results for Checkout no longer fit: the next run will measure again before load starts unless you calibrate again here.'
    // Current before the click, with the consequence already stated beside the button.
    expect(container.querySelector('[data-out-of-date]')).toBeNull()
    expect(container.querySelector('.goal-calibration-receipt')!.textContent).not.toMatch(/out of date/i)
    expect(button('Use recommended VUser bounds').parentElement!.textContent).toContain(consequence)
    await click('Use recommended VUser bounds (12–90)')
    expect(latest).toMatchObject({ min_vusers: 12, max_vusers: 90 })
    expect(container.querySelector('.goal-calibration-settings > [role="status"]')!.textContent).toBe(`Min VUsers set to 12 and max VUsers to 90 (were 5 and 50). ${consequence}`)
    const column = container.querySelector('th[data-out-of-date="true"]')!
    expect(column.textContent).toContain('Checkout · out of date')
    expect(column.textContent).toContain('Out of date: the max VUsers changed since this was measured. The next run measures again before load starts.')
  })

  it('disables headroom and pacing while calibration is off', () => {
    const { calibrate } = heldCalibrate()
    act(() => root.render(<Harness calibrate={calibrate} />))
    expect(container.querySelector<HTMLInputElement>('input[type="number"]')?.disabled).toBe(true)
    expect(checkbox('Apply the calibrated cycle as pacing').disabled).toBe(true)
  })
})
