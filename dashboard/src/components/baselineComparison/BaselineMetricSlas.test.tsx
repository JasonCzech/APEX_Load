// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it } from 'vitest'
import BaselineMetricSlas from './BaselineMetricSlas'
import type { RunIdentity } from './model'

const baselines = [{ id: 'base-1', name: 'Baseline run' }] as RunIdentity[]
const side = (status: string, observed: number | undefined, threshold: number) => ({ status, observed, unit: 'ms', statistic: 'avg', comparator: 'lte', threshold, severity: 'fail' })

it('renders nothing without metric SLAs', async () => {
  const node = document.createElement('div'); const root = createRoot(node)
  try {
    await act(async () => root.render(<BaselineMetricSlas rows={[]} baselines={baselines} />))
    expect(node.innerHTML).toBe('')
  } finally {
    await act(async () => root.unmount())
  }
})

it('pairs each side with its own limit and marks one-sided SLAs', async () => {
  const node = document.createElement('div'); const root = createRoot(node)
  try {
    await act(async () => root.render(<BaselineMetricSlas baselines={baselines} rows={[
      { key: 'sla:latency', description: 'Average route latency at most 100 ms', current: side('fail', 180, 100), baselines: { 'base-1': side('pass', 60, 200) } },
      { key: 'sla:new', description: 'Average route jitter at most 5 ms', current: side('pass', 2, 5), baselines: {} },
      { key: 'provider-pinned:x', description: 'Average cpu at most 90%', legacy: true, baselines: { 'base-1': side('pass', 70, 90) } },
    ]} />))
    const rows = Array.from(node.querySelectorAll('tbody tr')).map(row => row.textContent ?? '')
    expect(rows[0]).toContain('Fail · 180 ms'); expect(rows[0]).toContain('Limit: average at most 100 ms')
    expect(rows[0]).toContain('Pass · 60 ms'); expect(rows[0]).toContain('Limit: average at most 200 ms')
    expect(rows[1]).toContain('Not judged')
    expect(rows[2]).toContain('Provider-pinned'); expect(rows[2]).toContain('Not judged')
    expect(Array.from(node.querySelectorAll('thead th')).map(th => th.textContent)).toEqual(['Metric SLA', 'Current', 'Baseline run'])
  } finally {
    await act(async () => root.unmount())
  }
})
