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
    expect(container.querySelector('.provisional-reading-heading > span')?.textContent).toMatch(/^20 VUsers, .+ to .+: 3 changes$/)
    expect(text()).toContain('It is in doubt whether this level carried its load: A load generator held high CPU')
    expect(text()).toMatch(/Checkout P95 rose at .+ \(\+240 ms\)/)
    expect(text()).toContain('2 more changes are not listed.')
    expect(text()).toContain('Resource pressure · Low confidence')
    expect(text()).toContain('Based on Orders CPU (+30%)')
    expect(Array.from(container.querySelectorAll('li')).map(item => item.textContent)).toContain('Comparison with a baseline run')
    expect(text()).not.toMatch(/root cause/i)
    expect(container.querySelector('[role="alert"], [data-tone]')).toBeNull()
  })

  it('never says that a level without changes is healthy', async () => {
    await show([reading({ state: 'nothing_found', changes: [], possible_explanations: [], validity: { verdict: 'valid', reasons: [] } })])
    expect(text()).toContain('No change was found within this level. That does not mean the run is healthy: a change that came with the load step is not looked for.')
    expect(text()).not.toContain('Possible explanations')
    expect(text()).toContain('Still missing')
  })

  it('says a skipped level in one line and keeps earlier levels', async () => {
    await show([reading({ sequence: 2, state: 'skipped', skipped_reason: 'The controller did not have the time or memory to read this level.', changes: [], possible_explanations: [] }), reading()])
    expect(text()).toContain('Level not read. The controller did not have the time or memory to read this level.')
    const earlier = container.querySelector('details')
    expect(earlier?.querySelector('summary')?.textContent).toBe('Earlier levels (1)')
    expect(earlier?.textContent).toContain('Checkout P95')
    // What a level showed is below the level.
    expect(earlier?.querySelectorAll('h4')).toHaveLength(1)
    expect(Array.from(earlier?.querySelectorAll('h5') ?? []).map(heading => heading.textContent)).toContain('Possible explanations')
  })

  it('says how exactly each start is known, and only names a first change when it can be told', async () => {
    const [change] = reading().changes
    await show([reading({ changes: [{ ...change, onset_uncertainty_ms: 60_000, may_be_first: true }, { ...change, title: 'Search P95' }] })])
    expect(text()).toContain('What moved first')
    expect(text()).toMatch(/Checkout P95 rose at .+ ± 60 s \(\+240 ms\)/)
    expect(text()).not.toContain('may have been first')
    expect(container.querySelector('ol')).toBeNull()

    await show([reading({ order_unclear: true, changes: [{ ...change, may_be_first: true }, { ...change, title: 'Search P95', may_be_first: true }, { ...change, title: 'Pay P95' }] })])
    expect(text()).not.toContain('What moved first')
    expect(text()).toContain('Which of these moved first cannot be told')
    expect(Array.from(container.querySelectorAll('li')).filter(item => item.textContent?.includes('may have been first'))).toHaveLength(2)
  })

  it('says why the first change cannot be told, for starts that are close and for starts minutes apart', async () => {
    const at = (title: string, onset: string) => ({ ...reading().changes[0], title, onset, onset_uncertainty_ms: 10_000, may_be_first: true })
    const throttled = at('Throttled requests', '2026-12-20T10:02:00Z')
    const show2 = (...changes: ReturnType<typeof at>[]) => show([reading({ order_unclear: true, changes })])
    const close = 'too close for how exactly they are known'
    const requests = 'measured on requests that may belong to a change that seems to have begun later'
    await show2(throttled, at('Checkout P95', '2026-12-20T10:02:15Z'))
    expect(text()).toContain(close)
    expect(text()).not.toContain(requests)
    await show2(throttled, at('Checkout P95', '2026-12-20T10:07:00Z'))
    expect(text()).not.toContain(close)
    expect(text()).toContain(requests)
    await show2(throttled, at('Checkout P95', '2026-12-20T10:07:00Z'), at('Search P95', '2026-12-20T10:07:05Z'))
    expect(text()).toContain(`some start times are ${close}, and some were ${requests}`)
    // The others are not listed, so why cannot be said.
    await show2(throttled)
    expect(text()).toContain('Which of these moved first cannot be told.')
  })

  it('does not say that a change of spread or of the slowest results is a rise', async () => {
    const [change] = reading().changes
    await show([reading({ changes: [{ ...change, pattern: 'dispersion', amount: '+40 ms spread' }, { ...change, title: 'Search P95', pattern: 'tail' }] })])
    expect(text()).toMatch(/Checkout P95 became more variable at .+ \(\+40 ms spread\)/)
    expect(text()).toContain('Search P95 rose for its slowest results only at')
  })

  it('says when only the last part of a level was read', async () => {
    await show([reading({ level: { ...reading().level, read_from: '2026-12-20T10:03:00Z' } })])
    expect(text()).toMatch(/Only the level since .+ was read: the controller no longer holds its first part/)
    expect(text()).not.toContain('What moved first')
  })

  it('says that an analysis takes over if there is one once the run has ended, and renders nothing without readings', async () => {
    await show([reading()], true)
    expect(text()).toContain('The run has ended. If the whole run is analyzed, that analysis replaces this when it completes. A project that does not analyze its runs automatically needs someone to request it.')
    await show([])
    expect(container.innerHTML).toBe('')
  })
})
