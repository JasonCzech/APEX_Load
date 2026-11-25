// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type {
  BrowserReplayEvent,
  ScriptDebugConcurrencyPreflightResponse,
  ScriptDebugLogEntry,
  ScriptDebugSession,
} from '../types/replay'
import DebugConcurrencyRunDialog from './DebugConcurrencyRunDialog'
import DebugConcurrencyStatusStrip from './DebugConcurrencyStatusStrip'
import {
  availableCapturedVUsers,
  DEBUG_CONCURRENCY_STORAGE_KEY,
  highestConcurrencyEventCursor,
  highestConcurrencyLogCursor,
  mergeConcurrencyCursorEvents,
  mergeConcurrencyCursorLogs,
  normalizeConcurrencyDialogDraft,
  toConcurrencyOptions,
} from './debugConcurrencyModel'
import { filterDebugLogs } from './useScriptReplayDebuggerController'
import { formatDebugLogEntry } from './scriptEditorReplayModel'
import { buildDebugWaterfallTree } from './waterfall/debugTree'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function makePreflightResponse(
  overrides: Partial<ScriptDebugConcurrencyPreflightResponse> = {},
): ScriptDebugConcurrencyPreflightResponse {
  return {
    valid: true,
    issues: [],
    warnings: [],
    limits: {
      max_vusers: 50,
      max_duration_seconds: 600,
      max_iterations: 100,
      max_per_project: 1,
      max_active: 4,
    },
    effective_settings: {
      pacing: '1.5s fixed',
      think_time: 'As scripted (500ms)',
      error_handling: 'Continue on error',
      log_level: 'info',
      network_profile: 'unlimited',
      iteration_cap: 3,
      iteration_cap_overridden: false,
      runtime_override_fields: ['pacing.fixed_delay_ms'],
    },
    data_requirements: [],
    ...overrides,
  }
}

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

let cleanup: (() => void) | null = null
afterEach(() => {
  cleanup?.()
  cleanup = null
  window.localStorage.clear()
  vi.useRealTimers()
})

beforeEach(() => {
  window.localStorage.clear()
})

function mount(node: React.ReactElement) {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  act(() => {
    root.render(node)
  })
  cleanup = () => {
    act(() => root.unmount())
    container.remove()
  }
  return container
}

describe('debugConcurrencyModel', () => {
  it('clamps stored drafts against controller limits and builds stop/capture payloads', () => {
    const normalized = normalizeConcurrencyDialogDraft({
      vusers: 999,
      stopMode: 'duration',
      durationSeconds: 10,
      rampUpSeconds: 20,
      thinkTime: 'ignore',
      sampledVUsers: 25,
    }, { max_vusers: 40, max_duration_seconds: 120, max_iterations: 25 })
    expect(normalized.vusers).toBe(40)
    expect(normalized.durationSeconds).toBe(10)
    expect(normalized.rampUpSeconds).toBe(9)
    expect(normalized.sampledVUsers).toBe(10)
    expect(normalized.thinkTime).toBe('ignore')

    expect(toConcurrencyOptions(normalized)).toEqual({
      vusers: 40,
      stop: { mode: 'duration', duration_seconds: 10 },
      ramp_up_seconds: 9,
      think_time: 'ignore',
      capture: { sampled_vusers: 10 },
    })
  })

  it('merges delta events and logs cleanly by cursor without duplicating entries', () => {
    const e0: BrowserReplayEvent = {
      event_id: 'ev-0',
      event_index: 0,
      phase: 'action',
      action_index: 0,
      action_name: 'Step A',
      action_type: 'request',
      target: '/a',
      started_at: '2026-11-24T00:00:00Z',
      completed_at: '2026-11-24T00:00:00.012Z',
      success: true,
      duration_ms: 12,
      vuser_id: 0,
      run_iteration: 1,
    }
    const e1: BrowserReplayEvent = {
      ...e0,
      event_id: 'ev-1',
      event_index: 1,
      vuser_id: 1,
      run_iteration: 1,
    }
    expect(highestConcurrencyEventCursor([e0, e1])).toBe(1)
    const mergedEvents = mergeConcurrencyCursorEvents([e0], [e0, e1])
    expect(mergedEvents.map(e => e.event_index)).toEqual([0, 1])

    const l0: ScriptDebugLogEntry = { id: 'l-0', seq: 1, timestamp: '2026-11-24T00:00:00Z', level: 'info', category: 'runtime', phase: 'action', message: 'first', vuser_id: 0, run_iteration: 1 }
    const l1: ScriptDebugLogEntry = { id: 'l-1', seq: 2, timestamp: '2026-11-24T00:00:01Z', level: 'error', category: 'runtime', phase: 'action', message: 'boom', vuser_id: 2, run_iteration: 1 }
    expect(highestConcurrencyLogCursor([l0, l1])).toBe(2)
    const mergedLogs = mergeConcurrencyCursorLogs([l0], [l0, l1])
    expect(mergedLogs.map(l => l.seq)).toEqual([1, 2])
    expect(availableCapturedVUsers(mergedEvents, mergedLogs)).toEqual([0, 1, 2])
  })

  it('filters debug logs by selected VUser id and groups waterfall strictly by VUser -> Iteration -> Transaction', () => {
    const logs: ScriptDebugLogEntry[] = [
      { id: '1', seq: 1, timestamp: '2026-11-24T00:00:00Z', level: 'info', category: 'runtime', phase: 'init', message: 'init once', vuser_id: -1 },
      { id: '2', seq: 2, timestamp: '2026-11-24T00:00:01Z', level: 'info', category: 'runtime', phase: 'action', message: 'v0 req', vuser_id: 0, run_iteration: 1 },
      { id: '3', seq: 3, timestamp: '2026-11-24T00:00:02Z', level: 'error', category: 'runtime', phase: 'action', message: 'v1 fail', vuser_id: 1, run_iteration: 1 },
    ]
    expect(filterDebugLogs(logs, 0, 'all', '', 'all').map(l => l.id)).toEqual(['1', '2', '3'])
    expect(filterDebugLogs(logs, 0, 'all', '', 1).map(l => l.id)).toEqual(['3'])
    expect(filterDebugLogs(logs, 0, 'all', '', -1).map(l => l.id)).toEqual(['1'])

    const at = (ms: number) => new Date(Date.UTC(2026, 10, 24, 12) + ms).toISOString()
    const events: BrowserReplayEvent[] = [
      { event_index: 0, phase: 'init', action_index: 0, action_name: 'Warmup', action_type: 'request', target: '/warmup', success: true, duration_ms: 15, started_at: at(0), completed_at: at(15), vuser_id: -1 },
      { event_index: 1, phase: 'action', action_index: 0, action_name: 'T_Login', action_type: 'source_transaction', target: '', success: true, duration_ms: 0, started_at: at(20), completed_at: at(20), vuser_id: 0, run_iteration: 1 },
      { event_index: 2, phase: 'action', action_index: 1, action_name: 'POST /login', action_type: 'request', method: 'POST', target: 'https://shop.test/login', status_code: 500, error_message: 'HTTP 500', success: false, duration_ms: 30, started_at: at(25), completed_at: at(55), vuser_id: 0, run_iteration: 1, source_transaction: 'T_Login' },
      { event_index: 3, phase: 'action', action_index: 2, action_name: 'T_Login', action_type: 'source_transaction', target: '', success: true, duration_ms: 35, started_at: at(55), completed_at: at(55), vuser_id: 0, run_iteration: 1 },
      { event_index: 4, phase: 'action', action_index: 1, action_name: 'POST /login', action_type: 'request', method: 'POST', target: 'https://shop.test/login', status_code: 409, success: false, duration_ms: 25, started_at: at(30), completed_at: at(55), vuser_id: 1, run_iteration: 2 },
    ]
    const tree = buildDebugWaterfallTree({ events, mode: 'concurrency' })
    expect(tree.roots.map(r => r.label)).toEqual(['VUser 0', 'VUser 1', 'Lifecycle (at once)'])
    expect(tree.roots[0].status).toBe('failed')
    expect(tree.roots[0].children.map(c => c.label)).toEqual(['Iteration 1'])
    expect(tree.roots[0].children[0].status).toBe('failed')
    expect(tree.roots[0].children[0].children.map(c => `${c.kind}:${c.label}`)).toEqual(['transaction:T_Login'])
    expect(tree.roots[0].children[0].children[0].status).toBe('failed')
    expect(tree.roots[1].children.map(c => c.label)).toEqual(['Iteration 2'])
    expect(tree.roots[1].status).toBe('failed')
    expect(tree.roots[2].children.map(c => c.label)).toEqual(['Init'])
    expect(tree.roots[2].status).toBe('passed')
  })
})

describe('DebugConcurrencyRunDialog', () => {
  it('runs debounced preflight, shows runtime settings, blocks ready:false, and starts valid runs', async () => {
    vi.useFakeTimers()
    const onPreflight = vi.fn<
      (c: ReturnType<typeof toConcurrencyOptions>) => Promise<ScriptDebugConcurrencyPreflightResponse>
    >()
      .mockResolvedValueOnce(makePreflightResponse({
        valid: false,
        issues: ['Insufficient pool rows: param.token has 2 rows for 5 VUsers'],
      }))
      .mockResolvedValueOnce(makePreflightResponse())
    const onStart = vi.fn().mockResolvedValue(undefined)
    const onClose = vi.fn()

    const container = mount(
      <DebugConcurrencyRunDialog
        scriptName="Checkout"
        protocol="http"
        onPreflight={onPreflight}
        onStart={onStart}
        onClose={onClose}
      />,
    )

    // Initial debounced preflight runs after 150ms.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(260)
    })
    await flush()
    expect(onPreflight).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('sends real traffic to')
    expect(container.textContent).toContain('Runtime settings used')
    expect(container.textContent).toContain('Session override')
    expect(container.textContent).toContain('Insufficient pool rows')

    const startBtn = () => container.querySelector<HTMLButtonElement>('button[type="submit"]')!
    expect(startBtn().disabled).toBe(true)

    // Change think time -> triggers second debounced preflight returning ready:true.
    const thinkSelect = container.querySelector<HTMLSelectElement>('select[id$="-think-time"]')!
    await act(async () => {
      thinkSelect.value = 'ignore'
      thinkSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(260)
    })
    await flush()
    expect(onPreflight).toHaveBeenCalledTimes(2)
    expect(startBtn().disabled).toBe(false)

    // Submit saves to localStorage and invokes onStart + onClose.
    const form = container.querySelector('form')!
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })
    await flush()
    expect(onStart).toHaveBeenCalledWith(expect.objectContaining({
      vusers: 5,
      think_time: 'ignore',
    }))
    expect(window.localStorage.getItem(DEBUG_CONCURRENCY_STORAGE_KEY)).toContain('"thinkTime":"ignore"')
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('lights up Network simulation override chip from web_runtime.network_simulation and keeps preflight stable when onPreflight identity changes', async () => {
    vi.useFakeTimers()
    const firstPreflight = vi.fn().mockResolvedValue(makePreflightResponse({
      effective_settings: {
        pacing: 'None',
        think_time: 'As scripted',
        error_handling: 'Stop',
        log_level: 'info',
        network_profile: 'Slow 3G',
        iteration_cap: 3,
        iteration_cap_overridden: false,
        runtime_override_fields: ['web_runtime.network_simulation'],
      },
    }))
    const secondPreflight = vi.fn().mockResolvedValue(makePreflightResponse())
    const onStart = vi.fn().mockResolvedValue(undefined)
    const onClose = vi.fn()

    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    cleanup = () => {
      act(() => root.unmount())
      container.remove()
    }

    act(() => {
      root.render(
        <DebugConcurrencyRunDialog
          scriptName="Checkout"
          protocol="http"
          onPreflight={firstPreflight}
          onStart={onStart}
          onClose={onClose}
        />,
      )
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(180)
    })
    await flush()
    expect(firstPreflight).toHaveBeenCalledTimes(1)
    const netTerm = Array.from(container.querySelectorAll('dt')).find(el => el.textContent === 'Network simulation')
    expect(netTerm?.nextElementSibling?.textContent).toContain('Slow 3G')
    expect(netTerm?.nextElementSibling?.textContent).toContain('Session override')

    // Parent re-renders with a new inline onPreflight function should not re-run preflight.
    act(() => {
      root.render(
        <DebugConcurrencyRunDialog
          scriptName="Checkout"
          protocol="http"
          onPreflight={secondPreflight}
          onStart={onStart}
          onClose={onClose}
        />,
      )
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(200)
    })
    await flush()
    expect(firstPreflight).toHaveBeenCalledTimes(1)
    expect(secondPreflight).not.toHaveBeenCalled()
  })
})

describe('DebugConcurrencyStatusStrip', () => {
  it('displays live VUsers, iterations, errors, elapsed clock, and switches Stop copy in stopping phase', () => {
    const onStop = vi.fn()
    const session: ScriptDebugSession = {
      id: 'sess-1',
      mode: 'concurrency',
      group: 'Checkout-debug',
      protocol: 'http',
      status: 'running',
      log_level: 'info',
      current_event_index: 0,
      break_on_failure: false,
      concurrency: {
        config: { vusers: 20, stop: { mode: 'duration', duration_seconds: 120 }, ramp_up_seconds: 10, think_time: 'script', capture: { sampled_vusers: 3 } },
      },
    }
    const container = mount(
      <DebugConcurrencyStatusStrip
        session={session}
        progress={{
          phase: 'steady',
          planned_vusers: 20,
          active_vusers: 12,
          started_vusers: 20,
          iterations_completed: 340,
          requests: 1020,
          transactions: 340,
          failures: 3,
          elapsed_ms: 42_000,
          duration_ms: 120_000,
          requests_per_sec: 24.5,
          errors_per_sec: 0.1,
        }}
        config={session.concurrency!.config}
        replaying={true}
        onStop={onStop}
      />,
    )
    expect(container.textContent).toContain('Steady')
    expect(container.textContent).toContain('12 of 20 VUsers active · 340 iterations · 3 errors · 00:42 of 02:00')
    const stopBtn = container.querySelector<HTMLButtonElement>('button')!
    expect(stopBtn.textContent).toBe('Stop')
    act(() => { stopBtn.click() })
    expect(onStop).toHaveBeenCalledTimes(1)
  })

  it('switches Stop after field input cleanly between iterations and duration, includes terminal init errors, and tags VUser logs', () => {
    const onPreflight = vi.fn().mockResolvedValue(makePreflightResponse())
    const onStart = vi.fn().mockResolvedValue(undefined)
    const onClose = vi.fn()
    const container = mount(
      <DebugConcurrencyRunDialog
        scriptName="Checkout"
        protocol="http"
        onPreflight={onPreflight}
        onStart={onStart}
        onClose={onClose}
      />,
    )
    const modeSelect = container.querySelector<HTMLSelectElement>('select[id$="-stop-mode"]')!
    const iterInput = container.querySelector<HTMLInputElement>('input[id$="-stop-value"]')!
    expect(iterInput.value).toBe('3')

    act(() => {
      modeSelect.value = 'duration'
      modeSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const durationInput = container.querySelector<HTMLInputElement>('input[id$="-stop-value"]')!
    expect(durationInput).not.toBe(iterInput)
    expect(durationInput.value).toBe('30')

    expect(formatDebugLogEntry({
      id: '1',
      timestamp: '2026-11-24T00:00:00Z',
      level: 'warn',
      category: 'action',
      phase: 'action',
      action_index: 0,
      message: 'slow step',
      vuser_id: 2,
    })).toContain('[VUser 2]')

    const failedInitSession: ScriptDebugSession = {
      id: 'sess-init-fail',
      mode: 'concurrency',
      group: 'Checkout-debug',
      protocol: 'http',
      status: 'failed',
      log_level: 'info',
      current_event_index: 0,
      break_on_failure: false,
      concurrency: {
        config: { vusers: 3, stop: { mode: 'iterations', iterations_per_vuser: 1 }, ramp_up_seconds: 0, think_time: 'script', capture: { sampled_vusers: 3 } },
        summary: {
          schema: 'apexload.script_debug_concurrency_summary.v1',
          outcome: 'failed',
          config: { vusers: 3, stop: { mode: 'iterations', iterations_per_vuser: 1 }, ramp_up_seconds: 0, think_time: 'script', capture: { sampled_vusers: 3 } },
          elapsed_ms: 1200,
          vusers: { planned: 3, started: 3, peak_active: 3, init_failures: 2 },
          iterations: { expected: 3, started: 1, completed: 1, passed: 1, failed: 0, interrupted: 0 },
          totals: { requests: 1, request_failures: 1, request_interrupted: 0, transactions: 0, transaction_failures: 0, transaction_interrupted: 0, throughput_rps: 0.8, steady_state_rps: 0.8, error_rate: 1, bytes_sent: 0, bytes_received: 0 },
          error_groups: [
            { class: 'http_status', action: 'Init request', phase: 'init', status_code: 500, message: 'HTTP 500', count: 2, vusers_affected: [0, 1], first_seen_offset_ms: 10, last_seen_offset_ms: 20 },
          ],
          evidence: { sampled_vuser_ids: [0], events_retained: 0, events_dropped: 0, failure_events_retained: 0, failure_events_dropped: 0, logs_retained: 0, logs_dropped: 0 },
          reconciliation: { status: 'consistent', sink_transactions: 0, engine_transactions: 0, sink_transaction_failures: 0, engine_transaction_errors: 0, sink_iterations_completed: 1, engine_iterations_completed: 1, engine_dropped_results: 0 },
        },
      },
    }
    const stripHost = mount(
      <DebugConcurrencyStatusStrip
        session={failedInitSession}
        progress={null}
        config={failedInitSession.concurrency!.config}
        replaying={false}
      />,
    )
    expect(stripHost.textContent).toContain('Failed')
    expect(stripHost.textContent).toContain('3 errors')
  })

  it('never rewrites user-typed inputs on preflight limits and keeps multi-VUser blockers off VUsers', async () => {
    vi.useFakeTimers()
    const onPreflight = vi.fn().mockResolvedValue(makePreflightResponse({
      valid: false,
      issues: ['Global multi-VUser debug limit reached.'],
      limits: {
        max_vusers: 50,
        max_duration_seconds: 600,
        max_iterations: 100,
        max_per_project: 1,
        max_active: 4,
      },
    }))
    const container = mount(
      <DebugConcurrencyRunDialog
        scriptName="Checkout"
        protocol="http"
        onPreflight={onPreflight}
        onStart={vi.fn().mockResolvedValue(undefined)}
        onClose={vi.fn()}
      />,
    )
    const modeSelect = container.querySelector<HTMLSelectElement>('select[id$="-stop-mode"]')!
    const vusersInput = () => container.querySelector<HTMLInputElement>('input[id$="-vusers"]')!
    const rampInput = () => container.querySelector<HTMLInputElement>('input[id$="-ramp-up"]')!
    const durationInput = () => container.querySelector<HTMLInputElement>('input[id$="-stop-value"]')!
    const startBtn = () => container.querySelector<HTMLButtonElement>('button[type="submit"]')!

    const setReactInputValue = (input: HTMLInputElement, value: string) => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    }

    await act(async () => {
      modeSelect.value = 'duration'
      modeSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      setReactInputValue(durationInput(), '15')
      setReactInputValue(rampInput(), '20')
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(250)
    })
    await flush()

    expect(onPreflight).toHaveBeenCalled()
    expect(rampInput().value).toBe('20')
    expect(container.textContent).toContain('Ramp-up must be strictly less than duration.')
    expect(container.textContent).toContain('Global multi-VUser debug limit reached.')
    expect(vusersInput().getAttribute('aria-invalid')).toBeNull()
    expect(startBtn().disabled).toBe(true)
  })

  it('preserves raised Edit & run initialConfig values before preflight limits arrive', async () => {
    vi.useFakeTimers()
    const onPreflight = vi.fn().mockResolvedValue(makePreflightResponse({
      limits: {
        max_vusers: 200,
        max_duration_seconds: 1200,
        max_iterations: 200,
        max_per_project: 1,
        max_active: 4,
      },
    }))
    const container = mount(
      <DebugConcurrencyRunDialog
        scriptName="Checkout"
        protocol="http"
        initialConfig={{
          vusers: 120,
          stop: { mode: 'iterations', iterations_per_vuser: 150 },
          ramp_up_seconds: 0,
          think_time: 'ignore',
          capture: { sampled_vusers: 5 },
        }}
        onPreflight={onPreflight}
        onStart={vi.fn().mockResolvedValue(undefined)}
        onClose={vi.fn()}
      />,
    )
    const vusersInput = container.querySelector<HTMLInputElement>('input[id$="-vusers"]')!
    const itersInput = container.querySelector<HTMLInputElement>('input[id$="-stop-value"]')!
    expect(vusersInput.value).toBe('120')
    expect(vusersInput.getAttribute('aria-invalid')).toBeNull()
    expect(itersInput.value).toBe('150')
    expect(itersInput.getAttribute('aria-invalid')).toBeNull()

    await act(async () => {
      await vi.advanceTimersByTimeAsync(250)
    })
    await flush()
    expect(vusersInput.value).toBe('120')
    expect(container.querySelector<HTMLButtonElement>('button[type="submit"]')!.disabled).toBe(false)
  })
})
