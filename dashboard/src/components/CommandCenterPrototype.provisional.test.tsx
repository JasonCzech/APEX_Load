// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { TestStatus, TestSummary } from '../types'
import { provisionalReadingFixture } from './provisionalReadingFixture'

const stream = vi.hoisted(() => ({ reading: undefined as unknown }))
const answer = vi.hoisted(() => ({ value: {} as unknown }))
vi.mock('./useExecutionMetricsStream', () => ({
  useExecutionMetricsStream: () => ({ localMetricsHistory: [], latestMetrics: undefined, provisionalReading: stream.reading, streamEpoch: 0 }),
}))
vi.mock('../hooks/api/useProvisionalReadingApi', () => ({ fetchProvisionalReadings: () => Promise.resolve(answer.value) }))

import CommandCenterPrototype from './CommandCenterPrototype'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const respond = (reason: string | undefined, readings: unknown[] = []) => {
  answer.value = { schema_version: 'apexload.root_cause_provisional.v1', available: readings.length > 0, reason, readings }
}

function run(status: TestStatus): TestSummary {
  return {
    id: 'run-1', name: 'Checkout', status, duration: '30m', total_vusers: 20,
    created_at: '2026-12-20T09:59:00Z', started_at: '2026-12-20T10:00:00Z',
    ...(status === 'COMPLETE' ? { ended_at: '2026-12-20T10:30:00Z' } : {}),
    groups: [{ name: 'Checkout', protocol: 'http', script_id: 'script-1', script_name: 'Checkout', vusers: 20 }],
    live_metrics: { timestamp: '2026-12-20T10:05:00Z', active_vusers: 20, tps: 2, avg_response_ms: 40, error_pct: 0, total_transactions: 120, total_errors: 0, p50_ms: 30, p90_ms: 50, p95_ms: 60, p99_ms: 80 },
  }
}

describe('CommandCenterPrototype provisional reading', () => {
  let container: HTMLDivElement
  let root: Root
  const render = async (status: TestStatus) => {
    await act(async () => {
      root.render(<CommandCenterPrototype testId="run-1" initialTest={run(status)} history={[]} />)
    })
    await act(async () => { await vi.dynamicImportSettled() })
  }
  const panel = () => container.querySelector('.provisional-reading')

  beforeEach(() => {
    window.localStorage.clear()
    stream.reading = undefined
    respond('none_yet')
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => { root.unmount() })
    vi.restoreAllMocks()
    container.remove()
  })

  it('shows nothing until a level was read, then the streamed reading', async () => {
    await render('RUNNING')
    expect(panel()).toBeNull()
    expect(container.textContent).toContain('No load level reading yet.')
    // The live region is there before what it announces.
    const announced = Array.from(container.querySelectorAll('.sr-only[aria-live="polite"]')).find(region => region.textContent === '')
    stream.reading = provisionalReadingFixture()
    await render('RUNNING')
    expect(panel()?.textContent).toContain('Checkout P95')
    expect(announced?.isConnected).toBe(true)
    expect(announced?.textContent).toMatch(/^Provisional load level reading\. 20 VUsers, .+: 3 changes$|^Provisional load level reading\. .+: 1 change$/)
    expect(container.textContent).not.toContain('No load level reading yet.')
    expect(panel()?.textContent).not.toContain('The run has ended')
  })

  it('keeps an ended run\'s reading, and shows none once the run\'s own analysis replaced it', async () => {
    respond('ended', [provisionalReadingFixture()])
    await render('COMPLETE')
    expect(panel()?.textContent).toContain('The run has ended.')
    await act(async () => { root.unmount() })
    root = createRoot(container)
    respond('replaced')
    await render('COMPLETE')
    expect(container.querySelector('[aria-label="Historical run snapshot"]')).not.toBeNull()
    expect(panel()).toBeNull()
  })
})
