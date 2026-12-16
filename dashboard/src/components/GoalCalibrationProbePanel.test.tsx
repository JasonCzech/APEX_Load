// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { GoalCalibrationProbeRequest, GoalCalibrationProbeResponse, GoalGroupCalibration } from '../types/goals'
import GoalCalibrationProbePanel from './GoalCalibrationProbePanel'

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

const receipt: GoalGroupCalibration = { group: 'Checkout', transactions_per_iter: 2, step1_tps: 5, step1_iter_ms: 400, step1_art_ms: 180, projected_peak_iter_ms: 900, calibrated_cycle_ms: 1200, baseline_think_cushion_ms: 800, recommended_peak_vusers: 60 }

function button(label: string): HTMLButtonElement {
  const found = [...document.body.querySelectorAll('button')].find(element => element.textContent === label)
  if (!found) throw new Error(`no button ${label}: ${document.body.textContent}`)
  return found as HTMLButtonElement
}

async function click(label: string) {
  await act(async () => {
    button(label).click()
  })
}

describe('GoalCalibrationProbePanel', () => {
  it('plans with dry runs, names the hosts, and sends traffic only once confirmed', async () => {
    const calibrate = vi.fn(async (scriptId: string, payload: GoalCalibrationProbeRequest): Promise<GoalCalibrationProbeResponse> => {
      if (payload.dry_run) {
        return scriptId === 'browser-script'
          ? { script_id: scriptId, target_hosts: [], deferred_reason: 'this protocol is calibrated when the run starts' }
          : { script_id: scriptId, content_revision: 'rev-7', target_hosts: ['shop.example.test', 'pay.example.test'], steps: [{ step: 1, tps: 5, seconds: 4 }, { step: 2, tps: 18, seconds: 5 }] }
      }
      return { script_id: scriptId, target_hosts: ['shop.example.test'], receipt: { ...receipt, group: payload.group ?? '' } }
    })
    const onReceipt = vi.fn()
    act(() => root.render(
      <GoalCalibrationProbePanel
        groups={[{ name: 'Checkout', scriptId: 'http-script', peakTps: 100 }, { name: 'Browse', scriptId: 'browser-script', peakTps: 300 }, { name: 'Empty', scriptId: '', peakTps: 10 }]}
        maxVUsers={200}
        calibrate={calibrate}
        identity="form-1"
        onReceipt={onReceipt}
      />,
    ))

    await click('Auto-calibrate scripts now')
    expect(calibrate).toHaveBeenCalledTimes(2)
    expect(calibrate.mock.calls.every(([, payload]) => payload.dry_run)).toBe(true)
    // max_vusers is split by peak: 100 of 400 TPS gets a quarter.
    expect(calibrate.mock.calls[0][1]).toMatchObject({ group: 'Checkout', peak_tps: 100, max_vusers: 50 })
    const dialog = document.body.querySelector('[role="dialog"]')
    expect(dialog?.textContent).toContain('pay.example.test')
    expect(dialog?.textContent).toContain('shop.example.test')
    expect(dialog?.textContent).toContain('about 9 seconds')
    expect(dialog?.textContent).toContain('Not probed: this protocol is calibrated when the run starts')

    await click('Cancel')
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(calibrate).toHaveBeenCalledTimes(2)

    await click('Auto-calibrate scripts now')
    await click('Send traffic and calibrate')
    const probes = calibrate.mock.calls.filter(([, payload]) => !payload.dry_run)
    expect(probes).toHaveLength(1)
    expect(probes[0][0]).toBe('http-script')
    // The probe is pinned to the revision whose hosts the author confirmed.
    expect(probes[0][1]).toMatchObject({ expected_content_revision: 'rev-7', expected_target_hosts: ['shop.example.test', 'pay.example.test'] })
    expect(onReceipt).toHaveBeenCalledWith('Checkout', expect.objectContaining({ group: 'Checkout', calibrated_cycle_ms: 1200 }), 'form-1')
    expect(container.textContent).toContain('Calibrated 1 group. Not probed here: Browse')
  })

  it('reports a failed probe and is disabled without a script and target', async () => {
    const calibrate = vi.fn(async (_scriptId: string, payload: GoalCalibrationProbeRequest): Promise<GoalCalibrationProbeResponse> => {
      if (payload.dry_run) return { script_id: 's', target_hosts: ['shop.example.test'], steps: [{ step: 1, tps: 5, seconds: 4 }] }
      throw new Error('the controller is already running its limit of calibration probes')
    })
    act(() => root.render(<GoalCalibrationProbePanel groups={[{ name: 'Checkout', scriptId: 's', peakTps: 10 }]} calibrate={calibrate} identity="form-1" onReceipt={vi.fn()} />))
    await click('Auto-calibrate scripts now')
    expect(calibrate.mock.calls[0][1].max_vusers).toBeUndefined()
    await click('Send traffic and calibrate')
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Calibrating Checkout failed: the controller is already running its limit of calibration probes')

    act(() => root.render(<GoalCalibrationProbePanel groups={[{ name: 'Checkout', scriptId: '', peakTps: 10 }]} calibrate={calibrate} identity="form-1" onReceipt={vi.fn()} />))
    expect(button('Auto-calibrate scripts now').disabled).toBe(true)
  })

  it('sends the scenario\'s headroom with the dry run and the probe, and omits it when unset', async () => {
    const calibrate = vi.fn(async (scriptId: string, payload: GoalCalibrationProbeRequest): Promise<GoalCalibrationProbeResponse> => payload.dry_run
      ? { script_id: scriptId, content_revision: 'rev-1', target_hosts: ['shop.example.test'], steps: [{ step: 1, tps: 1, seconds: 4 }] }
      : { script_id: scriptId, target_hosts: ['shop.example.test'], receipt: { ...receipt, headroom_pct: 0 } })
    act(() => root.render(<GoalCalibrationProbePanel groups={[{ name: 'Checkout', scriptId: 's', peakTps: 10 }]} headroomPct={0} calibrate={calibrate} identity="form-1" onReceipt={vi.fn()} />))
    await click('Auto-calibrate scripts now')
    await click('Send traffic and calibrate')
    expect(calibrate.mock.calls.map(([, payload]) => payload.headroom_pct)).toEqual([0, 0])

    calibrate.mockClear()
    act(() => root.render(<GoalCalibrationProbePanel groups={[{ name: 'Checkout', scriptId: 's', peakTps: 10 }]} calibrate={calibrate} identity="form-2" onReceipt={vi.fn()} />))
    await click('Auto-calibrate scripts now')
    expect(calibrate.mock.calls[0][1]).not.toHaveProperty('headroom_pct')
  })

  it('tells the author the controller is busy when it answers 503', async () => {
    const calibrate = vi.fn(async (): Promise<GoalCalibrationProbeResponse> => { throw Object.assign(new Error('Service Unavailable'), { status: 503 }) })
    act(() => root.render(<GoalCalibrationProbePanel groups={[{ name: 'Checkout', scriptId: 's', peakTps: 10 }]} calibrate={calibrate} identity="form-1" onReceipt={vi.fn()} />))
    await click('Auto-calibrate scripts now')
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Could not plan calibration: The controller is busy with other calibration probes. Try again shortly.')
  })

  it('turns calibration on when the author asks for the probe, not when a receipt lands', async () => {
    const onStart = vi.fn()
    const calibrate = vi.fn(async (): Promise<GoalCalibrationProbeResponse> => ({ script_id: 's', target_hosts: [], steps: [] }))
    act(() => root.render(<GoalCalibrationProbePanel groups={[{ name: 'Checkout', scriptId: 's', peakTps: 10 }]} calibrate={calibrate} identity="form-1" onStart={onStart} onReceipt={vi.fn()} />))
    expect(onStart).not.toHaveBeenCalled()
    await click('Auto-calibrate scripts now')
    expect(onStart).toHaveBeenCalledTimes(1)
  })
})

/** A calibrate mock whose probes wait until released, recording each request's signal. */
function heldCalibrate() {
  const signals: AbortSignal[] = []
  const releases: Array<() => void> = []
  const calibrate = vi.fn((scriptId: string, payload: GoalCalibrationProbeRequest, options?: { signal?: AbortSignal }): Promise<GoalCalibrationProbeResponse> => {
    if (options?.signal) signals.push(options.signal)
    if (payload.dry_run) return Promise.resolve({ script_id: scriptId, content_revision: 'rev-1', target_hosts: ['shop.example.test'], steps: [{ step: 1, tps: 1, seconds: 4 }] })
    // The held probe ignores its signal, as a slow server might, until released.
    return new Promise(resolve => { releases.push(() => resolve({ script_id: scriptId, target_hosts: ['shop.example.test'], receipt: { ...receipt, group: payload.group ?? '' } })) })
  })
  const releaseAll = async () => { await act(async () => { releases.splice(0).forEach(release => release()) }) }
  return { calibrate, signals, releaseAll }
}

describe('GoalCalibrationProbePanel cancellation', () => {
  const groups = [{ name: 'Checkout', scriptId: 'http-script', peakTps: 10 }]

  it('aborts a probe and drops its receipt when the form changes', async () => {
    const { calibrate, signals, releaseAll } = heldCalibrate()
    const onReceipt = vi.fn()
    act(() => root.render(<GoalCalibrationProbePanel groups={groups} calibrate={calibrate} identity="scenario-a" onReceipt={onReceipt} />))
    await click('Auto-calibrate scripts now')
    await click('Send traffic and calibrate')
    expect(container.textContent).toContain('Calibrating Checkout (1 of 1)')
    const probeSignal = signals[signals.length - 1]

    // Another scenario is opened in the same builder.
    act(() => root.render(<GoalCalibrationProbePanel groups={groups} calibrate={calibrate} identity="scenario-b" onReceipt={onReceipt} />))
    expect(probeSignal.aborted).toBe(true)
    expect(container.textContent).not.toContain('Calibrating Checkout')
    await releaseAll()
    expect(onReceipt).not.toHaveBeenCalled()
    expect(container.textContent).not.toContain('Calibrated 1 group')
  })

  it('aborts on unmount and does not start a second probe beside one still finishing', async () => {
    const { calibrate, signals, releaseAll } = heldCalibrate()
    const onReceipt = vi.fn()
    act(() => root.render(<GoalCalibrationProbePanel groups={groups} calibrate={calibrate} identity="form-1" onReceipt={onReceipt} />))
    await click('Auto-calibrate scripts now')
    await click('Send traffic and calibrate')
    const probeSignal = signals[signals.length - 1]

    act(() => root.unmount())
    expect(probeSignal.aborted).toBe(true)
    root = createRoot(container)
    act(() => root.render(<GoalCalibrationProbePanel groups={groups} calibrate={calibrate} identity="form-1" onReceipt={onReceipt} />))
    const callsBefore = calibrate.mock.calls.length
    await click('Auto-calibrate scripts now')
    expect(calibrate.mock.calls.length).toBe(callsBefore)
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('Another calibration probe is still finishing. Try again when it ends.')

    await releaseAll()
    expect(onReceipt).not.toHaveBeenCalled()
    await click('Auto-calibrate scripts now')
    expect(document.body.querySelector('[role="dialog"]')).not.toBeNull()
  })
})
