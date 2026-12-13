// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import TimelineHeatmapCard, { type TimelineHeatmapTab } from './TimelineHeatmapCard'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function Harness({ initial = 'timeline', note }: { initial?: TimelineHeatmapTab; note?: string }) {
  const [tab, setTab] = useState<TimelineHeatmapTab>(initial)
  return <TimelineHeatmapCard tab={tab} onTabChange={setTab} timeline={<p data-testid="timeline">timeline</p>} heatmap={<p data-testid="heatmap">heatmap</p>} heatmapNote={note} />
}

describe('TimelineHeatmapCard', () => {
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

  const tabs = () => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
  const panel = (name: string) => container.querySelector<HTMLElement>(`[role="tabpanel"][aria-labelledby="${tabs().find(tab => tab.textContent === name)!.id}"]`)!

  it('opens on the timeline, draws the heatmap only once its tab is opened, and keeps it afterwards', async () => {
    await act(async () => root.render(<Harness />))
    expect(tabs().map(tab => tab.textContent)).toEqual(['Synchronized timeline', 'Load impact heatmap'])
    expect(tabs()[0].getAttribute('aria-selected')).toBe('true')
    expect(panel('Synchronized timeline').hidden).toBe(false)
    expect(container.querySelector('[data-testid="heatmap"]')).toBeNull()

    await act(async () => tabs()[1].click())
    expect(tabs()[1].getAttribute('aria-selected')).toBe('true')
    expect(panel('Load impact heatmap').hidden).toBe(false)
    expect(panel('Synchronized timeline').hidden).toBe(true)
    expect(container.querySelector('[data-testid="heatmap"]')).not.toBeNull()

    await act(async () => tabs()[0].click())
    expect(panel('Load impact heatmap').hidden).toBe(true)
    // Kept, so a selection made in it survives a look at the timeline.
    expect(container.querySelector('[data-testid="heatmap"]')).not.toBeNull()
  })

  it('marks the heatmap panel as the load-impact focus target and shows the note only with the heatmap', async () => {
    await act(async () => root.render(<Harness initial="heatmap" note="Latency distribution above now shows 40–60 VUsers." />))
    const heatmapPanel = panel('Load impact heatmap')
    expect(heatmapPanel.getAttribute('data-report-focus')).toBe('load-impact')
    expect(heatmapPanel.hidden).toBe(false)
    expect(heatmapPanel.textContent).toContain('Latency distribution above now shows 40–60 VUsers.')
    expect(panel('Synchronized timeline').textContent).not.toContain('40–60')
  })

  it('moves between tabs with the arrow keys', async () => {
    await act(async () => root.render(<Harness />))
    await act(async () => { tabs()[0].focus(); tabs()[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true })) })
    expect(document.activeElement).toBe(tabs()[1])
  })
})
