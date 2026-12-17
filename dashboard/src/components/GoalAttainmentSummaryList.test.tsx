// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import GoalAttainmentSummaryList from './GoalAttainmentSummaryList'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('GoalAttainmentSummaryList', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const attainment = { tolerance_pct: 10, window_seconds: 10, target_average_tps: 120, achieved_average_tps: 114.25, windows: 36, within_windows: 33, over_windows: 1, under_windows: 2 }

  it('shows the target, achieved and windows on target', () => {
    act(() => root.render(<GoalAttainmentSummaryList attainment={attainment} />))
    const text = container.textContent ?? ''
    expect(text).toContain('Target average120 TPS')
    expect(text).toContain('Achieved average114 TPS passed')
    expect(text).toContain('33 of 36 10 s windows within ±10% (1 over, 2 under)')
    expect(text).not.toContain('Attempted')
  })

  it('shows attempted only when present, and nothing without an attainment', () => {
    act(() => root.render(<GoalAttainmentSummaryList attainment={{ ...attainment, attempted_average_tps: 3.25 }} />))
    expect(container.textContent).toContain('Attempted average3.3 TPS passed and failed')
    act(() => root.render(<GoalAttainmentSummaryList />))
    expect(container.innerHTML).toBe('')
    act(() => root.render(<GoalAttainmentSummaryList attainment={{ ...attainment, windows: 0 }} />))
    expect(container.innerHTML).toBe('')
  })
})
