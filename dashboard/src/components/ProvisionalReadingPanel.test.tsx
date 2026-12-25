// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { ProvisionalReading } from '../types/provisionalReading'
import ProvisionalReadingPanel from './ProvisionalReadingPanel'
import { provisionalReadingFixture as reading } from './provisionalReadingFixture'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ProvisionalReadingPanel', () => {
  let container: HTMLDivElement
  let root: Root
  const show = (readings: ProvisionalReading[], ended = false) => act(async () => {
    root.render(<ProvisionalReadingPanel readings={readings} ended={ended} />)
  })
  const text = () => container.textContent ?? ''

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => { root.unmount() })
    container.remove()
  })

  it('shows the level, its validity, what moved, low-confidence explanations and what is missing', async () => {
    await show([reading({ more_changes: 2 })])
    expect(container.querySelector('h3')?.textContent).toBe('Load level reading Provisional')
    expect(container.querySelector('[aria-live="polite"]')?.textContent).toMatch(/^20 VUsers, .+ to .+: 3 changes$/)
    expect(text()).toContain('It is in doubt whether this level carried its load: A load generator held high CPU')
    expect(text()).toMatch(/Checkout P95 rose at .+ \(\+240 ms\)/)
    expect(text()).toContain('2 more moved later.')
    expect(text()).toContain('Resource pressure · Low confidence')
    expect(text()).toContain('Based on Orders CPU (+30%)')
    expect(Array.from(container.querySelectorAll('li')).map(item => item.textContent)).toContain('Comparison with a baseline run')
    expect(text()).not.toMatch(/root cause/i)
    expect(container.querySelector('[role="alert"], [data-tone]')).toBeNull()
  })

  it('never says that a level without changes is healthy', async () => {
    await show([reading({ state: 'nothing_found', changes: [], possible_explanations: [], validity: { verdict: 'valid', reasons: [] } })])
    expect(text()).toContain('No change was found within this level. That does not mean the run is healthy.')
    expect(text()).not.toContain('Possible explanations')
    expect(text()).toContain('Still missing')
  })

  it('says a skipped level in one line and keeps earlier levels', async () => {
    await show([reading({ sequence: 2, state: 'skipped', skipped_reason: 'The controller did not have the time or memory to read this level.', changes: [], possible_explanations: [] }), reading()])
    expect(text()).toContain('Level not read. The controller did not have the time or memory to read this level.')
    const earlier = container.querySelector('details')
    expect(earlier?.querySelector('summary')?.textContent).toBe('Earlier levels (1)')
    expect(earlier?.textContent).toContain('Checkout P95')
  })

  it('says that the full analysis takes over once the run has ended, and renders nothing without readings', async () => {
    await show([reading()], true)
    expect(text()).toContain('The run has ended. The full analysis replaces this when it completes.')
    await show([])
    expect(container.innerHTML).toBe('')
  })
})
