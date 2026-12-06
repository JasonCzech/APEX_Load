// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import ReleaseReadinessSummary from './ReleaseReadinessSummary'
import type { RunArchiveReport } from '../../types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ReleaseReadinessSummary', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container) })
  afterEach(async () => { await act(async () => root.unmount()); container.remove() })

  it('answers the release trend when no acceptance criteria are set, and leaves the risks to Findings', async () => {
    const report = {
      verdict: { status: 'Not assessed', conditional: true, failed: false, explanation: '' },
      completeness: { score_pct: 92 },
      generated_findings: [{ id: 'F-01', title: 'Recurring error pattern', severity: 'major', observed: '"got 503" occurred 915 time(s)' }],
      release_trend: { release_id: 'r', release_name: 'PI29', run_count: 2, has_baseline: true, regressed: true, regressions: ['error rate regressed'], current: { run_name: 'Run B' }, baseline: { run_name: 'Run A' }, trajectory: {} },
    } as unknown as RunArchiveReport
    await act(async () => root.render(<ReleaseReadinessSummary report={report} />))
    expect(container.textContent).toContain('No acceptance criteria are set for this run')
    expect(container.textContent).toContain('Regressed against Run A: error rate regressed.')
    expect(container.textContent).not.toContain('Top risks')
    expect(container.textContent).not.toContain('Recurring error pattern')
    // The Confidence chip carries evidence coverage.
    expect(container.textContent).not.toContain('92%')
  })

  it('stays out of the way when acceptance criteria give a verdict', async () => {
    await act(async () => root.render(<ReleaseReadinessSummary report={{ verdict: { status: 'Pass', conditional: false, failed: false, explanation: '' } } as unknown as RunArchiveReport} />))
    expect(container.textContent).toBe('')
    const verdict = {
      status: 'Fail', conditional: false, failed: true, explanation: '3 of 4 transactions exceeded P95 ≤ 800 ms.',
      reasons: [{ kind: 'latency', criterion: 'P95 ≤ 800 ms', limit: 800, unit: 'ms', failed: 3, evaluated: 4, worst: { name: 'InquireDispatchWorkOrderList', value: 1149, over_pct: 43.6 } }],
    }
    await act(async () => root.render(<ReleaseReadinessSummary report={{ verdict } as unknown as RunArchiveReport} />))
    expect(container.textContent).toBe('')
  })
})
