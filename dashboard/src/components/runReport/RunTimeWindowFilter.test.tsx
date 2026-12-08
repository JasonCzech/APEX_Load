// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint } from '../../types'
import RunTimeWindowFilter from './RunTimeWindowFilter'

function makePoints(): MetricsHistoryPoint[] {
  const start = Date.parse('2026-11-28T21:00:00Z')
  return Array.from({ length: 6 }, (_, i) => ({
    time: `21:0${i}:00`,
    timestampMs: start + i * 60_000,
    relativeMs: i * 60_000,
    vusers: (i + 1) * 2,
    tps: i + 1,
    avgMs: 50 + i * 20,
    errorPct: i === 4 ? 5 : 0,
    p50: 40,
    p90: 80,
    p95: 100 + i * 30,
    p99: 150,
    sampleWindowSeconds: 60,
  }))
}

describe('RunTimeWindowFilter', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('renders minimap dual sliders, summary stats, and inline exact time range without a details accordion', async () => {
    const onRangeChange = vi.fn()
    await act(async () => {
      root.render(
        <RunTimeWindowFilter
          data={makePoints()}
          startedAt="2026-11-28T21:00:00Z"
          startIndex={1}
          endIndex={4}
          onRangeChange={onRangeChange}
          breachWindows={[{ start: Date.parse('2026-11-28T21:04:00Z'), end: Date.parse('2026-11-28T21:04:00Z') }]}
        />,
      )
    })

    // No <details> accordion inside the filter section
    expect(container.querySelector('details')).toBeNull()

    // Inline exact time range inputs are directly rendered inside the section
    expect(container.querySelector('.run-filter-inline-range form')).not.toBeNull()
    expect(container.textContent).toContain('Window span')
    expect(container.textContent).toContain('4 - 10')

    const buttons = Array.from(container.querySelectorAll('button'))
    const fullRunBtn = buttons.find(b => b.textContent === 'Full run')!
    const firstBreachBtn = buttons.find(b => b.textContent === 'First breach')!

    await act(async () => {
      fullRunBtn.click()
    })
    expect(onRangeChange).toHaveBeenCalledWith(0, 5)

    await act(async () => {
      firstBreachBtn.click()
    })
    expect(onRangeChange).toHaveBeenCalledWith(4, 4)

    const startSlider = container.querySelector<HTMLInputElement>('input[aria-label="Window start"]')!
    expect(startSlider).not.toBeNull()
  })
})
