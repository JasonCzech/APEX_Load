// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ControllersPage from './ControllersPage'

vi.unmock('./ux/DialogLayer')
vi.unmock('./ux/confirmAction')

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const getControllerInstancesMock = vi.fn()
const drainControllerSlotMock = vi.fn()
const resumeControllerSlotMock = vi.fn()
const getSystemSettingsMock = vi.fn()
const updateSystemSettingsMock = vi.fn()
const apiMock = {
  getControllerInstances: getControllerInstancesMock,
  drainControllerSlot: drainControllerSlotMock,
  resumeControllerSlot: resumeControllerSlotMock,
  getSystemSettings: getSystemSettingsMock,
  updateSystemSettings: updateSystemSettingsMock,
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

async function flushEffects() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

describe('ControllersPage', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    getControllerInstancesMock.mockReset()
    drainControllerSlotMock.mockReset()
    resumeControllerSlotMock.mockReset()
    getSystemSettingsMock.mockReset()
    updateSystemSettingsMock.mockReset()
    getSystemSettingsMock.mockResolvedValue(undefined)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => {
      root.unmount()
    })
    container.remove()
  })

  it('makes zero API requests when the signed-in user is not a system administrator', () => {
    act(() => {
      root.render(<ControllersPage canManage={false} />)
    })
    expect(container.textContent).toMatch(/Only system administrators can view live controller instances/i)
    expect(getControllerInstancesMock).not.toHaveBeenCalled()
  })

  it('renders live primary, worker, and standby controller rows and refreshes on demand', async () => {
    getControllerInstancesMock
      .mockResolvedValueOnce({
        generated_at: '2026-12-03T18:00:00Z',
        controllers: [
          {
            id: 'ctrl-primary',
            internal_addr: '10.0.0.10:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef123456',
            execution_slot: 0,
            state: 'accepting',
            wrapping_key_status: 'healthy',
            load_score: 0.24,
            load_components: { sessions: 0.25, metric_streams: 0.5, websocket_clients: 0.1, fanout_publish_failing: 0, fanout_subscribed: 1 },
            started_at: '2026-12-03T17:00:00Z',
            heartbeat_at: '2026-12-03T17:59:58Z',
            expires_at: '2026-12-03T18:00:18Z',
          },
          {
            id: 'ctrl-worker-1',
            internal_addr: '10.0.0.11:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef123456',
            execution_slot: 1,
            state: 'saturated',
            wrapping_key_status: 'healthy',
            load_score: 0.87,
            load_components: { sessions: 0.9, fanout_publish_failing: 1, fanout_subscribed: 0 },
            started_at: '2026-12-03T17:01:00Z',
            heartbeat_at: '2026-12-03T17:59:59Z',
            expires_at: '2026-12-03T18:00:19Z',
          },
          {
            id: 'ctrl-standby',
            internal_addr: '10.0.0.12:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef123456',
            execution_slot: null,
            state: 'standby',
            wrapping_key_status: 'unconfigured',
            load_score: 0.05,
            started_at: '2026-12-03T17:02:00Z',
            heartbeat_at: '2026-12-03T17:59:57Z',
            expires_at: '2026-12-03T18:00:17Z',
          },
        ],
      })
      .mockResolvedValueOnce({
        generated_at: '2026-12-03T18:01:00Z',
        controllers: [
          {
            id: 'ctrl-primary',
            internal_addr: '10.0.0.10:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef123456',
            execution_slot: 0,
            state: 'accepting',
            wrapping_key_status: 'healthy',
            load_score: 0.12,
            started_at: '2026-12-03T17:00:00Z',
            heartbeat_at: '2026-12-03T18:00:59Z',
            expires_at: '2026-12-03T18:01:19Z',
          },
        ],
      })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    const text = container.textContent ?? ''
    expect(text).toContain('ctrl-primary')
    expect(text).toContain('ctrl-worker-1')
    expect(text).toContain('ctrl-standby')
    expect(text).toContain('Primary')
    expect(text).toContain('Worker')
    expect(text).toContain('Standby')
    expect(text).toContain('24%')
    expect(text).toContain('87%')
    expect(text).toContain('WebSocket clients: 10% · Metric streams: 50% · Hosted sessions: 25%')
    expect(text).toContain("Hosted sessions: 90% · Live events: publishing to other controllers is failing · Live events: not receiving other controllers' events")
    // A healthy controller's fan-out flags add nothing to its row.
    expect(text.split('Live events: publishing').length - 1).toBe(1)
    expect(text).toContain('Accepting')
    expect(text).toContain('Saturated')
    expect(text).toContain('—')
    expect(text).toMatch(/3 live controllers \(1 primary, 1 worker, 1 standby, 1 saturated\)/i)

    const refreshButton = Array.from(container.querySelectorAll('button')).find(btn => /Refresh controllers/i.test(btn.textContent ?? ''))
    expect(refreshButton).toBeTruthy()
    act(() => {
      refreshButton?.click()
    })
    await flushEffects()

    expect(container.textContent).toMatch(/1 live controller \(1 primary, 0 worker, 0 standby\)/i)
    expect(getControllerInstancesMock).toHaveBeenCalledTimes(2)
  })

  it('labels a recovering worker and counts it in the summary', async () => {
    getControllerInstancesMock.mockResolvedValueOnce({
      generated_at: '2026-12-11T10:00:00Z',
      controllers: [
        {
          id: 'ctrl-primary',
          internal_addr: '10.0.0.10:8080',
          build_version: '2.5.0',
          build_commit: 'abcdef123456',
          execution_slot: 0,
          state: 'accepting',
          wrapping_key_status: 'healthy',
          load_score: 0.2,
          started_at: '2026-12-11T09:00:00Z',
          heartbeat_at: '2026-12-11T09:59:58Z',
          expires_at: '2026-12-11T10:00:18Z',
        },
        {
          id: 'ctrl-worker-1',
          internal_addr: '10.0.0.11:8080',
          build_version: '2.5.0',
          build_commit: 'abcdef123456',
          execution_slot: 1,
          state: 'recovering',
          wrapping_key_status: 'healthy',
          load_score: 0.01,
          started_at: '2026-12-11T09:01:00Z',
          heartbeat_at: '2026-12-11T09:59:59Z',
          expires_at: '2026-12-11T10:00:19Z',
        },
      ],
    })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    const text = container.textContent ?? ''
    expect(text).toContain('Recovering')
    expect(text).toMatch(/2 live controllers \(1 primary, 1 worker, 0 standby, 1 recovering\)/i)
  })

  it('surfaces load errors cleanly without crashing', async () => {
    getControllerInstancesMock.mockRejectedValueOnce(new Error('permission denied'))
    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    const alert = container.querySelector('[role="alert"]')
    expect(alert?.textContent).toMatch(/Could not load controller instances: permission denied/i)
  })

  it('supports draining and resuming worker slots plus saving scaling thresholds', async () => {
    const scaleState = {
      desired_slots: 2,
      desired_replicas: 3,
      held_desired_replicas: 0,
      standbys: 1,
      max_slots: 8,
      draining_slots: [],
      manual_drain_slots: [],
      retired_slots: [],
    }
    getControllerInstancesMock
      .mockResolvedValueOnce({
        generated_at: '2026-12-03T18:00:00Z',
        scale_state: scaleState,
        controllers: [
          {
            id: 'ctrl-worker-1',
            internal_addr: '10.0.0.11:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef1',
            execution_slot: 1,
            state: 'accepting',
            wrapping_key_status: 'healthy',
            load_score: 0.25,
            started_at: '2026-12-03T17:00:00Z',
            heartbeat_at: '2026-12-03T17:59:58Z',
            expires_at: '2026-12-03T18:00:18Z',
          },
        ],
      })
      .mockResolvedValueOnce({
        generated_at: '2026-12-03T18:00:05Z',
        scale_state: { ...scaleState, manual_drain_slots: [1] },
        controllers: [
          {
            id: 'ctrl-worker-1',
            internal_addr: '10.0.0.11:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef1',
            execution_slot: 1,
            state: 'draining',
            wrapping_key_status: 'healthy',
            load_score: 0.25,
            started_at: '2026-12-03T17:00:00Z',
            heartbeat_at: '2026-12-03T18:00:04Z',
            expires_at: '2026-12-03T18:00:24Z',
          },
        ],
      })
    getSystemSettingsMock.mockResolvedValue({
      revision: 'rev-1',
      controller_scaling: {
        placement_threshold: 0.75,
        scale_out_threshold: 0.80,
        release_hysteresis: 0.10,
        max_active_metric_streams_per_slot: 64,
        max_hosted_sessions_per_slot: 32,
        scale_out_cooldown_seconds: 60,
        scale_in_cooldown_seconds: 300,
        max_slots: 6,
        standbys: 2,
      },
    })
    drainControllerSlotMock.mockResolvedValue({ ...scaleState, manual_drain_slots: [1] })
    updateSystemSettingsMock.mockResolvedValue({ revision: 'rev-2' })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    expect(container.textContent).toContain('Fleet target: 2 / 8 active slots')
    const drainBtn = Array.from(container.querySelectorAll('button')).find(btn => /Drain slot 1/i.test(btn.textContent ?? ''))
    expect(drainBtn).toBeTruthy()
    await act(async () => {
      drainBtn?.click()
    })
    await flushEffects()
    const cancelBtn = document.querySelector<HTMLButtonElement>('[role="alertdialog"] .btn-secondary')
    expect(cancelBtn).toBeTruthy()
    await act(async () => {
      cancelBtn?.click()
    })
    await flushEffects()
    expect(drainControllerSlotMock).not.toHaveBeenCalled()

    await act(async () => {
      drainBtn?.click()
    })
    await flushEffects()
    const confirmBtn = document.querySelector<HTMLButtonElement>('[role="alertdialog"] .btn-danger')
    expect(confirmBtn?.textContent).toBe('Drain slot 1')
    await act(async () => {
      confirmBtn?.click()
    })
    await flushEffects()
    expect(drainControllerSlotMock).toHaveBeenCalledWith(1)
    expect(container.textContent).toContain('Resume slot 1')

    const form = container.querySelector('form')
    expect(form).toBeTruthy()
    act(() => {
      form?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushEffects()
    expect(updateSystemSettingsMock).toHaveBeenCalledWith(
      expect.objectContaining({
        revision: 'rev-1',
        controller_scaling: expect.objectContaining({
          max_slots: 6,
          standbys: 2,
          placement_threshold: 0.75,
        }),
      }),
    )
  })

  it('rejects empty or invalid thresholds, edits stream/session limits, syncs saved values, and distinguishes auto-drain', async () => {
    getControllerInstancesMock.mockResolvedValue({
      generated_at: '2026-12-03T18:00:00Z',
      scale_state: {
        desired_slots: 2,
        desired_replicas: 3,
        held_desired_replicas: 0,
        standbys: 1,
        max_slots: 8,
        draining_slots: [2],
        manual_drain_slots: [1],
        retired_slots: [],
      },
      controllers: [
        {
          id: 'ctrl-worker-1',
          internal_addr: '10.0.0.11:8080',
          build_version: '2.5.0',
          build_commit: 'abcdef1',
          execution_slot: 1,
          state: 'draining',
          wrapping_key_status: 'healthy',
          load_score: 0.25,
          started_at: '2026-12-03T17:00:00Z',
          heartbeat_at: '2026-12-03T17:59:58Z',
          expires_at: '2026-12-03T18:00:18Z',
        },
        {
          id: 'ctrl-worker-2',
          internal_addr: '10.0.0.12:8080',
          build_version: '2.5.0',
          build_commit: 'abcdef1',
          execution_slot: 2,
          state: 'draining',
          wrapping_key_status: 'healthy',
          load_score: 0.10,
          started_at: '2026-12-03T17:00:00Z',
          heartbeat_at: '2026-12-03T17:59:58Z',
          expires_at: '2026-12-03T18:00:18Z',
        },
      ],
    })
    getSystemSettingsMock
      .mockResolvedValueOnce({
        revision: 'rev-1',
        controller_scaling: {
          placement_threshold: 0.75,
          scale_out_threshold: 0.80,
          release_hysteresis: 0.10,
          max_active_metric_streams_per_slot: 64,
          max_hosted_sessions_per_slot: 32,
          scale_out_cooldown_seconds: 60,
          scale_in_cooldown_seconds: 300,
          max_slots: 4,
          standbys: 1,
        },
      })
      // The save re-reads the current settings before it writes.
      .mockResolvedValueOnce({
        revision: 'rev-1',
        controller_scaling: {
          placement_threshold: 0.75,
          scale_out_threshold: 0.80,
          release_hysteresis: 0.10,
          max_active_metric_streams_per_slot: 64,
          max_hosted_sessions_per_slot: 32,
          scale_out_cooldown_seconds: 60,
          scale_in_cooldown_seconds: 300,
          max_slots: 4,
          standbys: 1,
        },
      })
      .mockRejectedValueOnce(new Error('settings refresh unavailable'))
    updateSystemSettingsMock.mockResolvedValue({
      revision: 'rev-2',
      controller_scaling: {
        placement_threshold: 0.75,
        scale_out_threshold: 0.80,
        release_hysteresis: 0.10,
        max_active_metric_streams_per_slot: 96,
        max_hosted_sessions_per_slot: 48,
        scale_out_cooldown_seconds: 60,
        scale_in_cooldown_seconds: 300,
        max_slots: 6,
        standbys: 2,
      },
    })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    // Manual drain gets a Resume button; auto-drain displays Auto-draining and never calls resume.
    expect(container.textContent).toContain('Resume slot 1')
    expect(container.textContent).toContain('Auto-draining')
    expect(container.textContent).not.toContain('Resume slot 2')

    const findInput = (labelText: string): HTMLInputElement => {
      const label = Array.from(container.querySelectorAll('label.setting-field')).find(el =>
        (el.textContent ?? '').includes(labelText),
      )
      const input = label?.querySelector('input')
      if (!input) throw new Error(`missing input for ${labelText}`)
      return input as HTMLInputElement
    }
    const setInputValue = (input: HTMLInputElement, value: string) => {
      const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
      descriptor?.set?.call(input, value)
      input.dispatchEvent(new Event('input', { bubbles: true }))
      input.dispatchEvent(new Event('change', { bubbles: true }))
    }

    // Clearing placement threshold fails validation client-side instead of sending 0.
    const placementInput = findInput('Placement threshold')
    act(() => {
      setInputValue(placementInput, '')
    })
    const form = container.querySelector('form')!
    act(() => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushEffects()
    expect(updateSystemSettingsMock).not.toHaveBeenCalled()
    expect(container.querySelector('[role="alert"]')?.textContent).toMatch(/Placement threshold/i)

    // Restore valid thresholds and update capacity + slot/standby limits.
    act(() => {
      setInputValue(placementInput, '0.75')
      setInputValue(findInput('Max metric streams / slot'), '96')
      setInputValue(findInput('Max hosted sessions / slot'), '48')
      setInputValue(findInput('Max slots'), '5')
      setInputValue(findInput('Standbys'), '2')
    })
    act(() => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushEffects()

    expect(updateSystemSettingsMock).toHaveBeenCalledWith(
      expect.objectContaining({
        controller_scaling: expect.objectContaining({
          max_active_metric_streams_per_slot: 96,
          max_hosted_sessions_per_slot: 48,
          max_slots: 5,
          standbys: 2,
        }),
      }),
    )
    // Synced directly from saved.controller_scaling even though follow-up getSystemSettings rejected,
    // and the refresh error is surfaced instead of swallowed.
    expect(findInput('Max slots').value).toBe('6')
    expect(container.textContent).toContain('Could not load controller scaling settings: settings refresh unavailable')
  })

  it('shows LoadingState, EmptyState, all 7 load components, disables scaling when scale-out is off, and preserves dirty edits across polling', async () => {
    let resolvePending!: (val: unknown) => void
    const pendingPromise = new Promise(resolve => {
      resolvePending = resolve
    })
    getControllerInstancesMock.mockReturnValueOnce(pendingPromise)

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    expect(container.textContent).toContain('Loading controller instances…')

    await act(async () => {
      resolvePending({
        generated_at: '2026-12-03T18:00:00Z',
        scale_out_enabled: false,
        controllers: [],
      })
      await Promise.resolve()
    })
    await flushEffects()
    expect(container.textContent).toContain('No live controller instances yet.')

    act(() => {
      root.unmount()
      root = createRoot(container)
    })

    // Standalone scale-out-disabled mode renders notice + disabled scaling fieldset.
    getControllerInstancesMock.mockResolvedValue({
      generated_at: '2026-12-03T18:00:00Z',
      scale_out_enabled: false,
      controllers: [
        {
          id: 'ctrl-primary',
          internal_addr: '127.0.0.1:8080',
          build_version: '2.5.0',
          build_commit: 'abcdef1',
          execution_slot: 0,
          state: 'accepting',
          wrapping_key_status: 'unconfigured',
          load_score: 0.42,
          load_components: {
            cpu: 0.11,
            heap: 0.22,
            db_pool_wait: 0.33,
            fanout_lag: 0.44,
            websocket_clients: 0.15,
            metric_streams: 0.25,
            sessions: 0.42,
          },
          started_at: '2026-12-03T17:00:00Z',
          heartbeat_at: '2026-12-03T17:59:58Z',
          expires_at: '2026-12-03T18:00:18Z',
        },
      ],
    })
    getSystemSettingsMock.mockResolvedValue({
      revision: 'rev-off',
      controller_scaling: {
        placement_threshold: 0.75,
        scale_out_threshold: 0.80,
        release_hysteresis: 0.10,
        max_active_metric_streams_per_slot: 64,
        max_hosted_sessions_per_slot: 32,
        scale_out_cooldown_seconds: 60,
        scale_in_cooldown_seconds: 300,
      },
    })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    expect(container.textContent).toContain('Multi-controller scale-out is disabled')
    expect(container.textContent).toContain('APEXLOAD_CONTROLLER_SCALE_OUT')
    expect(container.textContent).not.toContain('APEXLOAD_CONTROLLER_SCALE_OUT_ENABLED')
    expect(container.textContent).toContain('CPU: 11%')
    expect(container.textContent).toContain('Memory: 22%')
    expect(container.textContent).toContain('DB pool: 33%')
    expect(container.textContent).toContain('Fan-out lag: 44%')
    expect(container.textContent).toContain('WebSocket clients: 15%')
    expect(container.textContent).toContain('Metric streams: 25%')
    expect(container.textContent).toContain('Hosted sessions: 42%')
    expect(container.textContent).not.toContain('Live events:')
    expect(container.textContent).toContain('Unconfigured')
    expect(container.querySelector('fieldset')?.disabled).toBe(true)

    // Scale-out enabled: dirty form edits survive 5s background poll and manual refresh.
    act(() => {
      root.unmount()
      root = createRoot(container)
    })
    vi.useFakeTimers()
    try {
      getControllerInstancesMock.mockReset().mockResolvedValue({
        generated_at: '2026-12-03T18:00:00Z',
        scale_out_enabled: true,
        autoscaling_enabled: false,
        scale_state: {
          desired_slots: 1,
          desired_replicas: 1,
          held_desired_replicas: 0,
          standbys: 0,
          max_slots: 4,
          draining_slots: [],
          manual_drain_slots: [],
          retired_slots: [],
        },
        controllers: [],
      })
      getSystemSettingsMock.mockReset().mockResolvedValue({
        revision: 'rev-on',
        controller_scaling: {
          placement_threshold: 0.75,
          scale_out_threshold: 0.80,
          release_hysteresis: 0.10,
          max_active_metric_streams_per_slot: 64,
          max_hosted_sessions_per_slot: 32,
          scale_out_cooldown_seconds: 60,
          scale_in_cooldown_seconds: 300,
          max_slots: 3,
        },
      })
      act(() => {
        root.render(<ControllersPage canManage />)
      })
      await act(async () => {
        await Promise.resolve()
        await Promise.resolve()
      })

      const maxSlotsLabel = Array.from(container.querySelectorAll('label.setting-field')).find(el =>
        (el.textContent ?? '').includes('Max slots'),
      )
      const maxSlotsInput = maxSlotsLabel!.querySelector('input') as HTMLInputElement
      expect(container.textContent).toContain('Fixed-replica scale-out mode')
      expect(maxSlotsInput.disabled).toBe(false)
      expect(maxSlotsInput.value).toBe('3')

      act(() => {
        const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
        descriptor?.set?.call(maxSlotsInput, '7')
        maxSlotsInput.dispatchEvent(new Event('input', { bubbles: true }))
        maxSlotsInput.dispatchEvent(new Event('change', { bubbles: true }))
      })

      await act(async () => {
        await vi.advanceTimersByTimeAsync(5000)
        await Promise.resolve()
      })
      expect(getControllerInstancesMock).toHaveBeenCalledTimes(2)
      expect(maxSlotsInput.value).toBe('7')

      const refreshBtn = Array.from(container.querySelectorAll('button')).find(btn => /Refresh controllers/i.test(btn.textContent ?? ''))
      act(() => {
        refreshBtn?.click()
      })
      await act(async () => {
        await Promise.resolve()
        await Promise.resolve()
      })
      expect(maxSlotsInput.value).toBe('7')

      const resetBtn = Array.from(container.querySelectorAll('button')).find(btn => /Reset changes/i.test(btn.textContent ?? ''))
      expect(resetBtn).toBeTruthy()
      act(() => {
        resetBtn?.click()
      })
      expect(maxSlotsInput.value).toBe('3')
    } finally {
      vi.useRealTimers()
    }
  })

  it('saves only the scaling section on top of the current settings, keeping edits made elsewhere', async () => {
    getControllerInstancesMock.mockResolvedValue({
      generated_at: '2026-12-03T18:00:00Z',
      scale_state: {
        desired_slots: 2,
        desired_replicas: 3,
        held_desired_replicas: 0,
        standbys: 1,
        max_slots: 8,
        draining_slots: [],
        manual_drain_slots: [],
        retired_slots: [],
      },
      controllers: [],
    })
    const scaling = {
      placement_threshold: 0.75,
      scale_out_threshold: 0.80,
      release_hysteresis: 0.10,
      max_active_metric_streams_per_slot: 64,
      max_hosted_sessions_per_slot: 32,
      scale_out_cooldown_seconds: 60,
      scale_in_cooldown_seconds: 300,
      max_slots: 4,
      standbys: 1,
    }
    getSystemSettingsMock
      .mockResolvedValueOnce({ revision: 'rev-1', general: { max_concurrent_tests: 5 }, controller_scaling: scaling })
      .mockResolvedValueOnce({ revision: 'rev-7', general: { max_concurrent_tests: 9 }, controller_scaling: scaling })
    updateSystemSettingsMock.mockResolvedValue({ revision: 'rev-8', general: { max_concurrent_tests: 9 }, controller_scaling: scaling })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()
    const form = container.querySelector('form')
    expect(form).toBeTruthy()
    act(() => {
      form?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushEffects()
    await flushEffects()

    expect(updateSystemSettingsMock).toHaveBeenCalledTimes(1)
    expect(updateSystemSettingsMock).toHaveBeenCalledWith(
      expect.objectContaining({
        revision: 'rev-7',
        general: { max_concurrent_tests: 9 },
        controller_scaling: expect.objectContaining({ max_slots: 4, standbys: 1 }),
      }),
    )
  })
  it('refuses to overwrite a scaling policy changed elsewhere since the page loaded', async () => {
    getControllerInstancesMock.mockResolvedValue({
      generated_at: '2026-12-03T18:00:00Z',
      scale_state: {
        desired_slots: 2,
        desired_replicas: 3,
        held_desired_replicas: 0,
        standbys: 1,
        max_slots: 8,
        draining_slots: [],
        manual_drain_slots: [],
        retired_slots: [],
      },
      controllers: [],
    })
    const scaling = {
      placement_threshold: 0.75,
      scale_out_threshold: 0.80,
      release_hysteresis: 0.10,
      max_active_metric_streams_per_slot: 64,
      max_hosted_sessions_per_slot: 32,
      scale_out_cooldown_seconds: 60,
      scale_in_cooldown_seconds: 300,
      max_slots: 4,
      standbys: 1,
    }
    getSystemSettingsMock
      .mockResolvedValueOnce({ revision: 'rev-1', controller_scaling: scaling })
      .mockResolvedValueOnce({ revision: 'rev-7', controller_scaling: { ...scaling, max_slots: 6 } })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()
    const form = container.querySelector('form')
    act(() => {
      form?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushEffects()
    await flushEffects()

    expect(updateSystemSettingsMock).not.toHaveBeenCalled()
    expect(container.textContent).toContain('The controller scaling policy was changed elsewhere since this page loaded.')
  })
  it('keeps the base of unsaved scaling edits across a refresh so a change made elsewhere is still caught', async () => {
    const scaleState = {
      desired_slots: 2,
      desired_replicas: 3,
      held_desired_replicas: 0,
      standbys: 1,
      max_slots: 8,
      draining_slots: [],
      manual_drain_slots: [],
      retired_slots: [],
    }
    const worker = {
      id: 'ctrl-worker-1',
      internal_addr: '10.0.0.11:8080',
      build_version: '2.5.0',
      build_commit: 'abcdef1',
      execution_slot: 1,
      state: 'accepting',
      wrapping_key_status: 'healthy',
      load_score: 0.25,
      started_at: '2026-12-03T17:00:00Z',
      heartbeat_at: '2026-12-03T17:59:58Z',
      expires_at: '2026-12-03T18:00:18Z',
    }
    getControllerInstancesMock.mockResolvedValue({ generated_at: '2026-12-03T18:00:00Z', scale_state: scaleState, controllers: [worker] })
    const scaling = {
      placement_threshold: 0.75,
      scale_out_threshold: 0.80,
      release_hysteresis: 0.10,
      max_active_metric_streams_per_slot: 64,
      max_hosted_sessions_per_slot: 32,
      scale_out_cooldown_seconds: 60,
      scale_in_cooldown_seconds: 300,
      max_slots: 4,
      standbys: 1,
    }
    const changedElsewhere = { revision: 'rev-7', controller_scaling: { ...scaling, max_slots: 6 } }
    getSystemSettingsMock
      .mockResolvedValueOnce({ revision: 'rev-1', controller_scaling: scaling })
      // The refresh after the drain and the save's re-read both see the other admin's change.
      .mockResolvedValue(changedElsewhere)
    drainControllerSlotMock.mockResolvedValue({ ...scaleState, manual_drain_slots: [1] })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    const maxSlotsInput = Array.from(container.querySelectorAll('label')).find(l => l.textContent?.includes('Max slots'))?.querySelector('input') as HTMLInputElement
    expect(maxSlotsInput).toBeTruthy()
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(maxSlotsInput, '5')
      maxSlotsInput.dispatchEvent(new Event('input', { bubbles: true }))
      maxSlotsInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const drainBtn = Array.from(container.querySelectorAll('button')).find(btn => /Drain slot 1/i.test(btn.textContent ?? ''))
    await act(async () => {
      drainBtn?.click()
    })
    await flushEffects()
    const confirmBtn = document.querySelector<HTMLButtonElement>('[role="alertdialog"] .btn-danger')
    await act(async () => {
      confirmBtn?.click()
    })
    await flushEffects()
    expect(drainControllerSlotMock).toHaveBeenCalledWith(1)
    expect(maxSlotsInput.value).toBe('5')

    const form = container.querySelector('form')
    act(() => {
      form?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    await flushEffects()
    await flushEffects()

    expect(updateSystemSettingsMock).not.toHaveBeenCalled()
    expect(container.textContent).toContain('The controller scaling policy was changed elsewhere since this page loaded.')
  })
})
