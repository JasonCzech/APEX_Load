// @vitest-environment jsdom

import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it } from 'vitest'

import BaselineDevices from './BaselineDevices'
import type { ComparisonSnapshot, Measurement } from './model'

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const step = (p90: number, failed = 0) => ({ p50: p90 / 2, device: { device: 'iPad', step: 'Open', runs: 150, failed, ui_samples: 150 - failed - 5, ui_p90_ms: p90 } }) as unknown as Measurement
const run = (id: string) => ({ id, name: id }) as ComparisonSnapshot['current']

describe('BaselineDevices columns', () => {
  it('puts P90, its change, failures and untimed runs in columns, with the noise between two baselines', async () => {
    const container = document.body.appendChild(document.createElement('div'))
    const root = createRoot(container)
    const cell = (p90: number) => ({ measurement: step(p90), delta: 1000 - p90, delta_pct: (1000 - p90) / p90 * 100, qualification: [], approximate: false })
    const snapshot = { current: run('B'), baselines: [run('A'), run('A2')], setup: [], devices: [{ id: 'd1', name: 'Open', group: 'devices', device: 'iPad', source: 'device', unit: 'ms', current: step(1000, 45), baselines: { A: cell(800), A2: cell(840) } }] }
    await act(async () => root.render(<BaselineDevices snapshot={snapshot} />))
    const heads = Array.from(container.querySelectorAll('thead tr:last-child th')).map(th => th.textContent)
    expect(heads).toEqual(['P90', 'Failed', 'Not timed', 'P90', 'Change in P90', 'Failed', 'Not timed', 'P90', 'Change in P90', 'Failed', 'Not timed'])
    const cells = Array.from(container.querySelectorAll('tbody td')).map(td => td.textContent)
    expect(cells).toEqual(['Open', '1000 msmedian 500 ms · 100 samples', '45 of 150', '5',
      '800 msmedian 400 ms · 145 samples', '+200 ms (+25.0%)', '0 of 150', '5',
      '840 msmedian 420 ms · 145 samples', '+160 ms (+19.0%)', '0 of 150', '5',
      '40 ms (5.0%)'])
    await act(async () => root.render(<BaselineDevices snapshot={{ ...snapshot, baselines: [run('A')] }} />))
    expect(container.textContent).not.toContain('Between baselines')
    act(() => root.unmount())
    container.remove()
  })
})
