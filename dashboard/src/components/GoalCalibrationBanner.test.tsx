// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import GoalCalibrationBanner from './GoalCalibrationBanner'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('GoalCalibrationBanner', () => {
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

  it('shows the group, step, rate, VUsers and length, and when load starts', () => {
    act(() => root.render(<GoalCalibrationBanner progress={{ group: 'checkout', index: 2, groups: 3, state: 'probing', step: 2, step_tps: 12.5, step_vusers: 8, step_seconds: 30 }} />))
    const text = container.textContent ?? ''
    expect(container.querySelector('section')?.getAttribute('aria-label')).toBe('Load calibration')
    expect(text).toContain('Load starts when calibration finishes.')
    expect(text).toContain('Calibrating checkout (group 2 of 3): step 2 of 2 at 12.5 TPS with 8 VUsers for about 30 s.')
    expect(text.split('Load starts when calibration finishes.')).toHaveLength(2)
    const facts = Object.fromEntries(Array.from(container.querySelectorAll('dl div')).map(row => [row.querySelector('dt')?.textContent, row.querySelector('dd')?.textContent]))
    expect(facts).toEqual({ Group: 'checkout (2 of 3)', Status: 'Probing', Step: '2 of 2', Rate: '12.5 TPS', VUsers: '8', 'Step length': 'About 30 s' })
  })

  it('names the warm-up iteration', () => {
    act(() => root.render(<GoalCalibrationBanner progress={{ group: 'checkout', index: 1, groups: 1, state: 'warming' }} />))
    expect(container.textContent).toContain('one warm-up iteration before step 1')
    expect(container.textContent).toContain('Warming up')
  })

  it('leaves out step facts once a group is done', () => {
    act(() => root.render(<GoalCalibrationBanner progress={{ group: 'checkout', index: 1, groups: 1, state: 'deferred', detail: 'no script' }} />))
    expect(container.textContent).toContain('Calibration skipped checkout: no script. It runs uncalibrated.')
    expect(container.querySelectorAll('dl div')).toHaveLength(2)
  })
})
