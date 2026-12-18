// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MetricsHistoryPoint, TestSummary } from '../types'
import type { GoalCalibrationProgress } from '../types/goals'

// Stand in for the live metrics stream: its history, and no calibration
// message yet (a page opened mid-step) unless a test sets one.
const streamHistory: MetricsHistoryPoint[] = []
const stream: { calibrationProgress?: GoalCalibrationProgress } = {}
vi.mock('./useExecutionMetricsStream', () => ({
  EXECUTION_STREAM_HISTORY_LIMIT: 5000,
  useExecutionMetricsStream: () => ({ localMetricsHistory: streamHistory, latestMetrics: undefined, calibrationProgress: stream.calibrationProgress }),
}))

import CommandCenterPrototype from './CommandCenterPrototype'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function goalTest(overrides: Partial<TestSummary>): TestSummary {
  const startedAt = new Date(Date.now() - 60_000).toISOString()
  return {
    id: 'live-goal',
    name: 'Goal run',
    status: 'RUNNING',
    duration: '5m',
    total_vusers: 4,
    created_at: startedAt,
    started_at: startedAt,
    scenario_mode: 'goal_oriented',
    goal_config: { target_average_tps: 10 },
    peak_active_vusers: 4,
    groups: [{ name: 'Store_Browse', protocol: 'http', script_id: 'script-browse', script_name: 'Store_Browse', vusers: 4 }],
    ...overrides,
  } as TestSummary
}

describe('CommandCenterPrototype goal comparison', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    streamHistory.splice(0, streamHistory.length)
    stream.calibrationProgress = undefined
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    vi.restoreAllMocks()
    container.remove()
  })

  it('shows the calibration banner from the run record before any WebSocket message', async () => {
    const test = goalTest({
      status: 'INITIALIZING',
      started_at: undefined,
      goal_calibration_progress: { group: 'Store_Browse', index: 1, groups: 2, state: 'probing', step: 2, step_tps: 6, step_vusers: 3, step_seconds: 20, updated_at: new Date().toISOString() },
    })
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-goal" initialTest={test} history={[]} />)
    })
    const banner = container.querySelector('[data-testid="goal-calibration-banner"]')
    expect(banner).not.toBeNull()
    expect(banner?.textContent).toContain('Load starts when calibration finishes.')
    expect(banner?.textContent).toContain('step 2 of 2 at 6.0 TPS with 3 VUsers for about 20 s')
    expect(banner?.textContent).toContain('Store_Browse (1 of 2)')
  })

  it('shows the run record\'s step when it is ahead of the last WebSocket message, and the message when that is ahead', async () => {
    const polled = (step: number) => goalTest({
      status: 'INITIALIZING',
      started_at: undefined,
      goal_calibration_progress: { group: 'Store_Browse', index: 1, groups: 1, state: 'probing', step, step_tps: step === 2 ? 18 : 5, step_vusers: 3, step_seconds: 20, updated_at: new Date().toISOString() },
    })
    const banner = () => container.querySelector('[data-testid="goal-calibration-banner"]')?.textContent ?? ''
    // The page missed the step 1 and step 2 messages: the last it heard was the warm-up.
    stream.calibrationProgress = { group: 'Store_Browse', index: 1, groups: 1, state: 'warming', step: 0, step_vusers: 1 }
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-goal" initialTest={polled(2)} history={[]} />)
    })
    expect(banner()).toContain('step 2 of 2 at 18.0 TPS')
    // A poll from before the latest message does not take the status back.
    stream.calibrationProgress = { group: 'Store_Browse', index: 1, groups: 1, state: 'probing', step: 2, step_tps: 18, step_vusers: 3, step_seconds: 20 }
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-goal" initialTest={polled(1)} history={[]} />)
    })
    expect(banner()).toContain('step 2 of 2 at 18.0 TPS')
  })

  it('labels the span the page holds, not "Whole run", when the history starts after the run did', async () => {
    // A 2 h run: the controller kept its last 10 minutes here, far under any count limit.
    const start = Date.now() - 2 * 3600_000
    for (let second = 0; second < 600; second++) {
      streamHistory.push({ time: `t${second}`, timestampMs: Date.now() - (600 - second) * 1000, vusers: 4, tps: 10, exactTps: 10, targetTps: 10, avgMs: 40, errorPct: 0, p50: 30, p90: 60, p95: 70, p99: 90 })
    }
    const removed = { group: 'Removed', transactions_per_iter: 1, step1_tps: 1, step1_iter_ms: 1, step1_art_ms: 1, projected_peak_iter_ms: 1, calibrated_cycle_ms: 800, baseline_think_cushion_ms: 0, recommended_peak_vusers: 4, pacing_applied: true }
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-goal" initialTest={goalTest({ started_at: new Date(start).toISOString(), duration: '3h', goal_config: { target_average_tps: 10, calibration: { groups: { Removed: removed } } } })} history={[]} />)
    })
    const wall = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Graph Wall')
    await act(async () => { wall?.click() })
    const card = container.querySelector('[data-chart-id="goal_target_comparison"]')
    expect(card?.querySelector('[data-testid="goal-comparison-scope"]')?.textContent).toBe('Last 9 min')
    expect(card?.textContent).toContain('This page keeps the newest points only')
    // The only receipt is for a group the run does not have.
    expect(card?.querySelector('[data-testid="goal-calibration-chip"]')?.textContent).toContain('Uncalibrated')
  })

  it('adds the target vs. achieved card to the Graph Wall for a run with a TPS target', async () => {
    const start = Date.now() - 60_000
    for (let second = 0; second < 40; second++) {
      streamHistory.push({ time: `t${second}`, timestampMs: start + second * 1000, vusers: 4, tps: 10, exactTps: 10, targetTps: 10, avgMs: 40, errorPct: 0, p50: 30, p90: 60, p95: 70, p99: 90 })
    }
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-goal" initialTest={goalTest({ started_at: new Date(start).toISOString() })} history={[]} />)
    })
    expect(container.querySelector('[data-testid="goal-calibration-banner"]')).toBeNull()
    const wall = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Graph Wall')
    await act(async () => { wall?.click() })
    const card = container.querySelector('[data-chart-id="goal_target_comparison"]')
    expect(card).not.toBeNull()
    expect(card?.querySelector('.goal-comparison')?.getAttribute('data-surface')).toBe('graph-wall')
    expect(card?.textContent).toContain('Windows on target')
    expect(card?.querySelector('[data-testid="goal-calibration-chip"]')?.textContent).toContain('Uncalibrated')
    expect(card?.querySelector('[data-testid="goal-comparison-scope"]')?.textContent).toBe('Whole run')
  })
})
