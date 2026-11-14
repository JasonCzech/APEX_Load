// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { TestSummary } from '../types'

vi.mock('./useExecutionMetricsStream', () => ({
  useExecutionMetricsStream: () => ({ localMetricsHistory: [], latestMetrics: undefined }),
}))

import CommandCenterPrototype from './CommandCenterPrototype'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function runningTest(overrides: Partial<TestSummary> = {}): TestSummary {
  const startedAt = new Date(Date.now() - 60_000).toISOString()
  return {
    id: 'live-redaction',
    name: 'Redaction run',
    status: 'RUNNING',
    duration: '5m',
    total_vusers: 1,
    created_at: startedAt,
    started_at: startedAt,
    groups: [{ name: 'Checkout', protocol: 'http', script_id: 'script-checkout', script_name: 'Checkout', vusers: 1 }],
    ...overrides,
  }
}

describe('CommandCenterPrototype run-evidence redaction drop', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    vi.restoreAllMocks()
    container.remove()
  })

  it('tells the operator which groups run without script-value redaction', async () => {
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-redaction" initialTest={runningTest({ script_sourced_redaction_dropped_groups: ['Checkout'] })} history={[]} />)
    })
    const note = container.querySelector('[data-testid="command-redaction-dropped"]')
    expect(note?.textContent).toContain('"Checkout"')
    expect(note?.textContent).toContain('Secret-store values remain redacted')
  })

  it('says nothing when every group kept its redaction', async () => {
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-redaction" initialTest={runningTest()} history={[]} />)
    })
    expect(container.querySelector('[data-testid="command-redaction-dropped"]')).toBeNull()
  })
})
