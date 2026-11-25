// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it } from 'vitest'
import type { BrowserReplayEvent, BrowserReplayReport } from '../types/replay'
import type { DebugRunRecord } from './debuggerExperience'
import { DebugRunDiffPanel } from './DebugRunDiffPanel'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const at = (ms: number) => new Date(Date.UTC(2026, 10, 9, 12) + ms).toISOString()
const ev = (i: number, name: string, start: number, dur: number, ttfb: number, extra: Partial<BrowserReplayEvent> = {}): BrowserReplayEvent => ({
  phase: 'action', action_index: i, action_name: name, action_type: 'request', method: 'GET', target: `https://shop.test/${name}`, status_code: 200, success: true,
  started_at: at(start), completed_at: at(start + dur), duration_ms: dur, protocol_evidence: { timings: { ttfb_ms: ttfb, duration_ms: dur } }, ...extra,
})
const report = (events: BrowserReplayEvent[], start: string): BrowserReplayReport => ({ group: 'g', protocol: 'http', started_at: start, completed_at: start, success: events.every(e => e.success), events })
const record = (id: string, r: BrowserReplayReport): DebugRunRecord => ({ id, report: r, options: DEFAULT_REPLAY_OPTIONS, breakpoints: [], target: 'local', draft: true, failurePolicy: 'Continue' })

let cleanup: (() => void) | null = null
afterEach(() => { cleanup?.(); cleanup = null })

describe('DebugRunDiffPanel', () => {
  it('compares the latest run with the previous one and explains a row', () => {
    const older = record('r1', report([ev(0, 'Login', 0, 100, 90), ev(1, 'Cart', 100, 50, 40)], '2026-11-09T11:00:00Z'))
    const newer = record('r2', report([ev(0, 'Login', 0, 400, 390), ev(1, 'Cart', 400, 50, 40)], '2026-11-09T12:00:00Z'))
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    act(() => root.render(<DebugRunDiffPanel runs={[newer, older]} current={newer.report} />))
    cleanup = () => { act(() => root.unmount()); container.remove() }

    expect(container.querySelector('[role="treegrid"]')?.getAttribute('aria-label')).toBe('Run comparison')
    expect(container.textContent).toContain('Run slower by 300.0 ms')
    expect(container.textContent).toContain('Login: +300.0 ms, all in server')
    const login = [...container.querySelectorAll<HTMLElement>('.wf-row[data-node-id]')].find(r => r.querySelector('.wf-name-label')?.textContent === 'Login')!
    expect(login.querySelector('.wf-ghost')).not.toBeNull()
    expect(login.querySelector('.wf-delta-bar.slower')).not.toBeNull()
    expect(login.querySelector('.wf-delta-text')?.firstChild?.textContent).toBe('+300.0 ms')
    expect(login.querySelector('.wf-delta-text .sr-only')?.textContent).toBe(' vs baseline: +300.0 ms, all in server')
    act(() => login.click())
    const drawer = container.querySelector('[aria-label="Selected row details"]')!
    expect(drawer.textContent).toContain('Phase comparison')
    const waitRow = [...drawer.querySelectorAll('tr')].find(r => r.textContent?.includes('Waiting (TTFB)'))!
    expect(waitRow.textContent).toContain('90.0 ms')
    expect(waitRow.textContent).toContain('390.0 ms')
    expect(waitRow.textContent).toContain('+300.0 ms')

    // Swapping makes the newer run the baseline, so the change flips sign.
    act(() => [...container.querySelectorAll('button')].find(b => b.textContent === 'Swap')!.click())
    expect(container.textContent).toContain('Run faster by 300.0 ms')
    expect([...container.querySelectorAll('option')].some(o => o.textContent?.includes('Largest change'))).toBe(true)
  })

  it('asks for a second run when only one exists', () => {
    const only = record('r1', report([ev(0, 'Login', 0, 100, 90)], '2026-11-09T11:00:00Z'))
    const container = document.createElement('div')
    const root = createRoot(container)
    act(() => root.render(<DebugRunDiffPanel runs={[only]} current={only.report} />))
    cleanup = () => act(() => root.unmount())
    expect(container.textContent).toContain('Run the script again to compare')
  })

  it('shows VUser counts and per-row metric deltas when comparing two multi-VUser runs', () => {
    const baseSummary = {
      schema: 'apexload.script_debug_concurrency_summary.v1',
      outcome: 'passed',
      config: { vusers: 6, stop: { mode: 'iterations' as const, iterations_per_vuser: 2 }, ramp_up_seconds: 0, think_time: 'script' as const, capture: { sampled_vusers: 2 } },
      elapsed_ms: 1000,
      vusers: { planned: 6, started: 6, peak_active: 6, init_failures: 0 },
      iterations: { expected: 12, started: 12, completed: 12, passed: 12, failed: 0, interrupted: 0 },
      totals: { requests: 12, request_failures: 0, request_interrupted: 0, transactions: 12, transaction_failures: 0, transaction_interrupted: 0, error_rate: 0, bytes_sent: 0, bytes_received: 0, throughput_rps: 12, steady_state_rps: 12 },
      requests: [{ name: 'Login', phase: 'action', count: 12, failures: 0, interrupted: 0, min_ms: 50, avg_ms: 90, p50_ms: 88, p90_ms: 98, p95_ms: 100, p99_ms: 110, max_ms: 120, bytes: 0 }],
      evidence: { sampled_vuser_ids: [0, 1], events_retained: 1, events_dropped: 0, failure_events_retained: 0, failure_events_dropped: 0, logs_retained: 0, logs_dropped: 0 },
      reconciliation: { status: 'consistent' as const, sink_transactions: 12, engine_transactions: 12, sink_transaction_failures: 0, engine_transaction_errors: 0, sink_iterations_completed: 12, engine_iterations_completed: 12, engine_dropped_results: 0 },
    }
    const currSummary = {
      ...baseSummary,
      outcome: 'failed',
      config: { ...baseSummary.config, vusers: 12 },
      vusers: { planned: 12, started: 12, peak_active: 12, init_failures: 0 },
      requests: [{ name: 'Login', phase: 'action', count: 24, failures: 3, interrupted: 0, min_ms: 50, avg_ms: 150, p50_ms: 140, p90_ms: 210, p95_ms: 250, p99_ms: 280, max_ms: 300, bytes: 0, percentile_quality: 'approximate' }],
    }
    const older: DebugRunRecord = { ...record('mr1', report([ev(0, 'Login', 0, 100, 90)], '2026-11-09T11:00:00Z')), concurrency: baseSummary.config, concurrencySummary: baseSummary }
    const newer: DebugRunRecord = { ...record('mr2', report([ev(0, 'Login', 0, 250, 220)], '2026-11-09T12:00:00Z')), concurrency: currSummary.config, concurrencySummary: currSummary }

    const container = document.createElement('div')
    const root = createRoot(container)
    act(() => root.render(<DebugRunDiffPanel runs={[newer, older]} current={newer.report} currentRecord={newer} />))
    cleanup = () => act(() => root.unmount())
    expect([...container.querySelectorAll('option')].some(o => o.textContent?.includes('12 VUsers'))).toBe(true)
    const table = container.querySelector('[aria-label="Multi-VUser metric comparison"]')
    expect(table).toBeTruthy()
    expect(table?.textContent).toContain('12 → 24 (+12)')
    expect(table?.textContent).toContain('0 → 3 (+3)')
    expect(table?.textContent).toContain('+150.0 ms')
  })
})
